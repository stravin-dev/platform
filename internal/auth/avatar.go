package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/image/webp"

	"stravin.dev/platform/pkg/id"
	"stravin.dev/platform/pkg/tenant"
)

const (
	// MaxAvatarUploadBytes is the hard 1 MiB limit enforced before full decode and at rest.
	MaxAvatarUploadBytes = 1 << 20
	// MaxAvatarDimension bounds single-axis decoded image dimensions against decompression bombs.
	MaxAvatarDimension = 4096
	// MaxAvatarPixels bounds total decoded pixels (4096 * 4096) against decompression bombs.
	MaxAvatarPixels = 16_777_216

	// AvatarSVGContentType is the MIME type for deterministically generated gradient-mesh SVGs.
	AvatarSVGContentType = "image/svg+xml"
	// AvatarCSPHeader isolates served avatar assets in a scriptless sandbox.
	AvatarCSPHeader = "default-src 'none'; sandbox"
	// AvatarGeneratedCacheControl caches deterministic generated SVGs for 1 hour.
	AvatarGeneratedCacheControl = "public, max-age=3600"
	// AvatarCustomCacheControl caches versioned custom avatars for 24 hours.
	AvatarCustomCacheControl = "public, max-age=86400"

	avatarJPEGQuality         = 88
	avatarJPEGQualityFallback = 75
)

var (
	pngMagic  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	jpegMagic = []byte{0xFF, 0xD8, 0xFF}
	riffMagic = []byte("RIFF")
	webpMagic = []byte("WEBP")
)

// AvatarAsset is a resolved avatar ready to be served over HTTP.
type AvatarAsset struct {
	Data        []byte
	ContentType string
	ETag        string
	Custom      bool
}

// AvatarObject is a sanitized custom avatar stored in object storage.
type AvatarObject struct {
	Data        []byte
	ContentType string
	ETag        string
}

// AvatarGenerator is the GoF Strategy interface for deterministic fallback avatars.
type AvatarGenerator interface {
	Generate(seed string) AvatarAsset
}

// AvatarObjectStore abstracts custom avatar binary storage (S3/Floci or in-memory).
type AvatarObjectStore interface {
	Get(ctx context.Context, key string) (AvatarObject, error)
	Put(ctx context.Context, key string, obj AvatarObject) error
	Delete(ctx context.Context, key string) error
}

// AvatarRequest carries the lookup key and deterministic fallback seed for Chain of Responsibility resolution.
type AvatarRequest struct {
	ObjectKey string
	Seed      string
}

// AvatarHandler is a single link in the GoF Chain of Responsibility avatar resolution pipeline.
type AvatarHandler interface {
	Resolve(ctx context.Context, req AvatarRequest) (AvatarAsset, bool, error)
}

// AvatarResolver executes a Chain of Responsibility (custom store -> deterministic generator).
type AvatarResolver struct {
	handlers []AvatarHandler
}

// NewAvatarResolver builds the default Chain of Responsibility: custom store first, then generator fallback.
func NewAvatarResolver(store AvatarObjectStore, gen AvatarGenerator) *AvatarResolver {
	if gen == nil {
		gen = GradientMeshGenerator{}
	}
	handlers := make([]AvatarHandler, 0, 2)
	if store != nil {
		handlers = append(handlers, storeAvatarHandler{store: store})
	}
	handlers = append(handlers, generatedAvatarHandler{gen: gen})
	return &AvatarResolver{handlers: handlers}
}

// Resolve walks the handler chain until a link produces an AvatarAsset.
func (r *AvatarResolver) Resolve(ctx context.Context, req AvatarRequest) (AvatarAsset, error) {
	for _, h := range r.handlers {
		asset, ok, err := h.Resolve(ctx, req)
		if err != nil {
			return AvatarAsset{}, err
		}
		if ok {
			return asset, nil
		}
	}
	return AvatarAsset{}, ErrNotFound
}

type storeAvatarHandler struct {
	store AvatarObjectStore
}

func (h storeAvatarHandler) Resolve(ctx context.Context, req AvatarRequest) (AvatarAsset, bool, error) {
	if strings.TrimSpace(req.ObjectKey) == "" {
		return AvatarAsset{}, false, nil
	}
	obj, err := h.store.Get(ctx, req.ObjectKey)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return AvatarAsset{}, false, nil
		}
		return AvatarAsset{}, false, err
	}
	etag := obj.ETag
	if etag == "" {
		etag = strongAvatarETag(obj.Data)
	}
	return AvatarAsset{
		Data:        obj.Data,
		ContentType: obj.ContentType,
		ETag:        etag,
		Custom:      true,
	}, true, nil
}

type generatedAvatarHandler struct {
	gen AvatarGenerator
}

func (h generatedAvatarHandler) Resolve(_ context.Context, req AvatarRequest) (AvatarAsset, bool, error) {
	return h.gen.Generate(req.Seed), true, nil
}

// GradientMeshGenerator is the default deterministic Strategy producing multi-stop radial mesh SVGs.
type GradientMeshGenerator struct{}

// Generate renders a byte-identical, scriptless gradient-mesh SVG deterministically seeded by SHA-256(seed).
func (GradientMeshGenerator) Generate(seed string) AvatarAsset {
	sum := sha256.Sum256([]byte(seed))

	baseHue := float64(int(sum[0])<<8|int(sum[1])) / 65535.0 * 360.0
	bg1 := hslToHex(baseHue, 0.56, 0.22)
	bg2 := hslToHex(math.Mod(baseHue+34, 360), 0.62, 0.14)
	bgAngle := int(sum[2]) % 360

	type meshBlob struct {
		id    string
		color string
		cx    int
		cy    int
		r     int
	}
	hueOffsets := [4]float64{25, 118, 212, 305}
	radiiBytes := [4]byte{sum[23], sum[24], sum[25], sum[26]}
	var blobs [4]meshBlob
	for i := range blobs {
		off := 3 + i*5
		h := math.Mod(baseHue+hueOffsets[i]+float64(sum[off]%40)-20, 360)
		if h < 0 {
			h += 360
		}
		s := 0.62 + (float64(sum[off+1])/255.0)*0.28
		l := 0.48 + (float64(sum[off+2])/255.0)*0.22
		cx := 12 + int(sum[off+3])%105
		cy := 12 + int(sum[off+4])%105
		r := 52 + int(radiiBytes[i])%44
		blobs[i] = meshBlob{
			id:    fmt.Sprintf("m%d", i),
			color: hslToHex(h, s, l),
			cx:    cx,
			cy:    cy,
			r:     r,
		}
	}

	var b strings.Builder
	b.Grow(1024)
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 128" width="128" height="128">`)
	b.WriteString(`<defs>`)
	fmt.Fprintf(&b, `<linearGradient id="bg" gradientTransform="rotate(%d 0.5 0.5)">`, bgAngle)
	fmt.Fprintf(&b, `<stop offset="0%%" stop-color="%s"/>`, bg1)
	fmt.Fprintf(&b, `<stop offset="100%%" stop-color="%s"/>`, bg2)
	b.WriteString(`</linearGradient>`)
	for _, blob := range blobs {
		fmt.Fprintf(&b, `<radialGradient id="%s" cx="50%%" cy="50%%" r="50%%">`, blob.id)
		fmt.Fprintf(&b, `<stop offset="0%%" stop-color="%s" stop-opacity="0.92"/>`, blob.color)
		fmt.Fprintf(&b, `<stop offset="55%%" stop-color="%s" stop-opacity="0.42"/>`, blob.color)
		fmt.Fprintf(&b, `<stop offset="100%%" stop-color="%s" stop-opacity="0"/>`, blob.color)
		b.WriteString(`</radialGradient>`)
	}
	b.WriteString(`</defs>`)
	b.WriteString(`<rect width="128" height="128" fill="url(#bg)"/>`)
	for _, blob := range blobs {
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="url(#%s)"/>`, blob.cx, blob.cy, blob.r, blob.id)
	}
	b.WriteString(`</svg>`)

	data := []byte(b.String())
	return AvatarAsset{
		Data:        data,
		ContentType: AvatarSVGContentType,
		ETag:        strongAvatarETag(data),
		Custom:      false,
	}
}

func hslToHex(h, s, l float64) string {
	c := (1 - math.Abs(2*l-1)) * s
	hp := math.Mod(h, 360) / 60.0
	x := c * (1 - math.Abs(math.Mod(hp, 2)-1))
	var r1, g1, b1 float64
	switch {
	case hp < 1:
		r1, g1, b1 = c, x, 0
	case hp < 2:
		r1, g1, b1 = x, c, 0
	case hp < 3:
		r1, g1, b1 = 0, c, x
	case hp < 4:
		r1, g1, b1 = 0, x, c
	case hp < 5:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	m := l - c/2
	r := uint8(math.Round((r1 + m) * 255))
	g := uint8(math.Round((g1 + m) * 255))
	b := uint8(math.Round((b1 + m) * 255))
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

// MemoryAvatarObjectStore is a concurrency-safe in-memory AvatarObjectStore for tests and local fallback.
type MemoryAvatarObjectStore struct {
	mu      sync.RWMutex
	objects map[string]AvatarObject
}

// NewMemoryAvatarObjectStore creates an empty in-memory avatar store.
func NewMemoryAvatarObjectStore() *MemoryAvatarObjectStore {
	return &MemoryAvatarObjectStore{
		objects: make(map[string]AvatarObject),
	}
}

// Get retrieves a custom avatar object by key, returning ErrNotFound if absent.
func (s *MemoryAvatarObjectStore) Get(_ context.Context, key string) (AvatarObject, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	obj, ok := s.objects[key]
	if !ok {
		return AvatarObject{}, ErrNotFound
	}
	cp := make([]byte, len(obj.Data))
	copy(cp, obj.Data)
	obj.Data = cp
	return obj, nil
}

// Put writes or overwrites a custom avatar object at key.
func (s *MemoryAvatarObjectStore) Put(_ context.Context, key string, obj AvatarObject) error {
	cp := make([]byte, len(obj.Data))
	copy(cp, obj.Data)
	obj.Data = cp
	if obj.ETag == "" {
		obj.ETag = strongAvatarETag(cp)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = obj
	return nil
}

// Delete removes a custom avatar object by key (idempotent when absent).
func (s *MemoryAvatarObjectStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, key)
	return nil
}

type avatarImageKind int

const (
	avatarKindUnknown avatarImageKind = iota
	avatarKindPNG
	avatarKindJPEG
	avatarKindWebP
)

func detectAvatarMagic(raw []byte) avatarImageKind {
	switch {
	case len(raw) >= len(pngMagic) && bytes.Equal(raw[:len(pngMagic)], pngMagic):
		return avatarKindPNG
	case len(raw) >= len(jpegMagic) && bytes.Equal(raw[:len(jpegMagic)], jpegMagic):
		return avatarKindJPEG
	case len(raw) >= 12 && bytes.Equal(raw[:4], riffMagic) && bytes.Equal(raw[8:12], webpMagic):
		return avatarKindWebP
	default:
		return avatarKindUnknown
	}
}

// SanitizeAvatarUpload validates size, real magic bytes, and pixel bounds, then decodes and re-encodes
// the image to strip EXIF and ancillary metadata while preserving alpha transparency for PNG and WebP.
func SanitizeAvatarUpload(raw []byte) (AvatarObject, error) {
	if len(raw) == 0 {
		return AvatarObject{}, fmt.Errorf("%w: avatar image payload is empty", ErrInvalidInput)
	}
	if len(raw) > MaxAvatarUploadBytes {
		return AvatarObject{}, fmt.Errorf("%w: avatar image exceeds 1 MiB limit", ErrPayloadTooLarge)
	}

	kind := detectAvatarMagic(raw)
	if kind == avatarKindUnknown {
		return AvatarObject{}, fmt.Errorf("%w: unsupported avatar format; only PNG, JPEG, and WebP are allowed", ErrInvalidInput)
	}

	cfg, err := decodeAvatarConfig(kind, raw)
	if err != nil {
		return AvatarObject{}, fmt.Errorf("%w: invalid or corrupt avatar image", ErrInvalidInput)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > MaxAvatarDimension || cfg.Height > MaxAvatarDimension ||
		int64(cfg.Width)*int64(cfg.Height) > MaxAvatarPixels {
		return AvatarObject{}, fmt.Errorf("%w: avatar image dimensions exceed maximum allowed (%dx%d)", ErrInvalidInput, MaxAvatarDimension, MaxAvatarDimension)
	}

	img, err := decodeAvatarImage(kind, raw)
	if err != nil {
		return AvatarObject{}, fmt.Errorf("%w: failed to decode avatar image", ErrInvalidInput)
	}

	outBytes, contentType, err := encodeSanitizedAvatar(kind, img)
	if err != nil {
		return AvatarObject{}, err
	}

	return AvatarObject{
		Data:        outBytes,
		ContentType: contentType,
		ETag:        strongAvatarETag(outBytes),
	}, nil
}

func decodeAvatarConfig(kind avatarImageKind, raw []byte) (image.Config, error) {
	r := bytes.NewReader(raw)
	switch kind {
	case avatarKindPNG:
		return png.DecodeConfig(r)
	case avatarKindJPEG:
		return jpeg.DecodeConfig(r)
	case avatarKindWebP:
		return webp.DecodeConfig(r)
	default:
		return image.Config{}, ErrInvalidInput
	}
}

func decodeAvatarImage(kind avatarImageKind, raw []byte) (image.Image, error) {
	r := bytes.NewReader(raw)
	switch kind {
	case avatarKindPNG:
		return png.Decode(r)
	case avatarKindJPEG:
		return jpeg.Decode(r)
	case avatarKindWebP:
		return webp.Decode(r)
	default:
		return nil, ErrInvalidInput
	}
}

func encodeSanitizedAvatar(kind avatarImageKind, img image.Image) ([]byte, string, error) {
	var buf bytes.Buffer
	switch kind {
	case avatarKindPNG, avatarKindWebP:
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", fmt.Errorf("%w: failed to re-encode png avatar", ErrInvalidInput)
		}
		if buf.Len() > MaxAvatarUploadBytes {
			buf.Reset()
			enc := png.Encoder{CompressionLevel: png.BestCompression}
			if err := enc.Encode(&buf, img); err != nil {
				return nil, "", fmt.Errorf("%w: failed to compress png avatar", ErrInvalidInput)
			}
			if buf.Len() > MaxAvatarUploadBytes {
				return nil, "", fmt.Errorf("%w: re-encoded avatar exceeds 1 MiB limit", ErrPayloadTooLarge)
			}
		}
		return buf.Bytes(), "image/png", nil
	case avatarKindJPEG:
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: avatarJPEGQuality}); err != nil {
			return nil, "", fmt.Errorf("%w: failed to re-encode jpeg avatar", ErrInvalidInput)
		}
		if buf.Len() > MaxAvatarUploadBytes {
			buf.Reset()
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: avatarJPEGQualityFallback}); err != nil {
				return nil, "", fmt.Errorf("%w: failed to compress jpeg avatar", ErrInvalidInput)
			}
			if buf.Len() > MaxAvatarUploadBytes {
				return nil, "", fmt.Errorf("%w: re-encoded avatar exceeds 1 MiB limit", ErrPayloadTooLarge)
			}
		}
		return buf.Bytes(), "image/jpeg", nil
	default:
		return nil, "", ErrInvalidInput
	}
}

// UserAvatarKey returns the single S3/object key for a user's custom avatar.
func UserAvatarKey(principalID string) string {
	return "avatars/users/" + strings.TrimSpace(principalID)
}

// OrgAvatarKey returns the single S3/object key for an organization's custom avatar.
func OrgAvatarKey(orgID string) string {
	return "avatars/orgs/" + strings.TrimSpace(orgID)
}

// UserAvatarSeed returns the immutable deterministic seed for a user's generated avatar.
func UserAvatarSeed(username string) string {
	return "user:" + strings.ToLower(strings.TrimSpace(username))
}

// OrgAvatarSeed returns the deterministic seed for an organization's generated avatar.
func OrgAvatarSeed(fullPath string) string {
	return "org:" + strings.ToLower(strings.TrimSpace(fullPath))
}

// DefaultUserAvatarURL returns the canonical BFF avatar URL for a user's generated SVG.
func DefaultUserAvatarURL(username string) string {
	return "/api/v1/avatars/users/" + url.PathEscape(strings.TrimSpace(username))
}

// CustomUserAvatarURL returns the versioned canonical BFF avatar URL for a user's custom avatar.
func CustomUserAvatarURL(username, version string) string {
	base := DefaultUserAvatarURL(username)
	if v := strings.TrimSpace(version); v != "" {
		return base + "?v=" + url.QueryEscape(v)
	}
	return base
}

// DefaultOrgAvatarURL returns the canonical BFF avatar URL for an organization's generated SVG.
func DefaultOrgAvatarURL(fullPath string) string {
	return "/api/v1/avatars/orgs/" + url.PathEscape(strings.TrimSpace(fullPath))
}

// CustomOrgAvatarURL returns the versioned canonical BFF avatar URL for an organization's custom avatar.
func CustomOrgAvatarURL(fullPath, version string) string {
	base := DefaultOrgAvatarURL(fullPath)
	if v := strings.TrimSpace(version); v != "" {
		return base + "?v=" + url.QueryEscape(v)
	}
	return base
}

func resolveUserAvatarURL(username, stored string) string {
	trimmed := strings.TrimSpace(stored)
	if trimmed == "" {
		return DefaultUserAvatarURL(username)
	}
	return trimmed
}

func resolveOrgAvatarURL(fullPath, stored string) string {
	trimmed := strings.TrimSpace(stored)
	if trimmed == "" {
		return DefaultOrgAvatarURL(fullPath)
	}
	// If the org was moved/renamed while having a custom avatar, preserve ?v=<ver> on the new full_path.
	if strings.HasPrefix(trimmed, "/api/v1/avatars/orgs/") {
		if parsed, err := url.Parse(trimmed); err == nil {
			return CustomOrgAvatarURL(fullPath, parsed.Query().Get("v"))
		}
	}
	return trimmed
}

func strongAvatarETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

func avatarVersionFromETag(etag string) string {
	return strings.Trim(strings.TrimSpace(etag), `"`)
}

// WriteAvatarResponse writes an AvatarAsset with security headers, ETag, Cache-Control, and 304 support.
func WriteAvatarResponse(w http.ResponseWriter, r *http.Request, asset AvatarAsset) {
	etag := asset.ETag
	if etag == "" {
		etag = strongAvatarETag(asset.Data)
	}
	cacheControl := AvatarGeneratedCacheControl
	if asset.Custom {
		cacheControl = AvatarCustomCacheControl
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", AvatarCSPHeader)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", cacheControl)

	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(asset.Data) //nolint:gosec // sanitized image or deterministic SVG served with sandbox CSP and nosniff
}

func matchesETag(ifNoneMatch, etag string) bool {
	if strings.TrimSpace(ifNoneMatch) == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" || cand == etag || strings.TrimPrefix(cand, "W/") == etag {
			return true
		}
	}
	return false
}

// --- Service Avatar Methods ---

// UserAvatarURLForPrincipal returns the canonical avatar_url for a principal (custom versioned or generated).
func (s *Service) UserAvatarURLForPrincipal(ctx context.Context, p Principal) string {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return DefaultUserAvatarURL(p.Username)
	}
	prof, err := s.store.GetUserProfile(ctx, tenantID, p.ID)
	if err != nil {
		return DefaultUserAvatarURL(p.Username)
	}
	return resolveUserAvatarURL(p.Username, prof.AvatarURL)
}

// GetUserAvatar resolves a user's avatar via Chain of Responsibility (custom S3/store -> deterministic SVG).
func (s *Service) GetUserAvatar(ctx context.Context, username string) (AvatarAsset, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return AvatarAsset{}, err
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return AvatarAsset{}, err
	}
	return s.avatarResolver.Resolve(ctx, AvatarRequest{
		ObjectKey: UserAvatarKey(target.ID),
		Seed:      UserAvatarSeed(target.Username),
	})
}

// resolvePersonalOrgOwner finds the owning principal for a personal organization.
func (s *Service) resolvePersonalOrgOwner(ctx context.Context, tenantID string, org Organization) (Principal, error) {
	if p, err := s.store.GetPrincipalByUsername(ctx, tenantID, org.Slug); err == nil {
		return p, nil
	}
	members, err := s.store.ListOrgMembershipsByOrg(ctx, tenantID, org.ID)
	if err != nil {
		return Principal{}, err
	}
	for _, m := range members {
		if m.Role == RoleOwner {
			return s.store.GetPrincipalByID(ctx, tenantID, m.PrincipalID)
		}
	}
	if len(members) > 0 {
		return s.store.GetPrincipalByID(ctx, tenantID, members[0].PrincipalID)
	}
	return Principal{}, ErrNotFound
}

// GetOrgAvatar resolves an organization's avatar via Chain of Responsibility (custom S3/store -> deterministic SVG).
// For personal organizations, it mirrors the owning user's avatar.
func (s *Service) GetOrgAvatar(ctx context.Context, orgRef string) (AvatarAsset, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return AvatarAsset{}, err
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return AvatarAsset{}, err
	}
	if org.IsPersonal {
		if owner, err := s.resolvePersonalOrgOwner(ctx, tenantID, org); err == nil {
			return s.avatarResolver.Resolve(ctx, AvatarRequest{
				ObjectKey: UserAvatarKey(owner.ID),
				Seed:      UserAvatarSeed(owner.Username),
			})
		}
	}
	return s.avatarResolver.Resolve(ctx, AvatarRequest{
		ObjectKey: OrgAvatarKey(org.ID),
		Seed:      OrgAvatarSeed(orgFullPath(org)),
	})
}

// UploadUserAvatar validates, sanitizes, and stores a custom avatar for username (self-only).
func (s *Service) UploadUserAvatar(ctx context.Context, username, callerPrincipalID string, raw []byte) (UserProfileView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID == "" {
		return UserProfileView{}, ErrUnauthorized
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID != target.ID {
		return UserProfileView{}, ErrForbidden
	}

	obj, err := SanitizeAvatarUpload(raw)
	if err != nil {
		return UserProfileView{}, err
	}
	if err := s.avatarStore.Put(ctx, UserAvatarKey(target.ID), obj); err != nil {
		return UserProfileView{}, err
	}

	profile, err := s.store.GetUserProfile(ctx, tenantID, target.ID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			return UserProfileView{}, err
		}
		rawID, idErr := id.NewID()
		if idErr != nil {
			return UserProfileView{}, idErr
		}
		profile = UserProfile{
			ID:            "prf_" + rawID,
			TenantID:      tenantID,
			PrincipalID:   target.ID,
			DisplayName:   target.Username,
			PinnedRepoIDs: []string{},
		}
	}
	profile.AvatarURL = CustomUserAvatarURL(target.Username, avatarVersionFromETag(obj.ETag))
	profile.UpdatedAt = s.now().UTC()
	if err := s.store.UpsertUserProfile(ctx, profile); err != nil {
		return UserProfileView{}, err
	}
	return s.GetUserProfile(ctx, target.Username, callerPrincipalID)
}

// DeleteUserAvatar deletes a user's custom avatar and restores the deterministic SVG fallback (self-only).
func (s *Service) DeleteUserAvatar(ctx context.Context, username, callerPrincipalID string) (UserProfileView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID == "" {
		return UserProfileView{}, ErrUnauthorized
	}
	target, err := s.store.GetPrincipalByUsername(ctx, tenantID, strings.TrimSpace(username))
	if err != nil {
		return UserProfileView{}, err
	}
	if callerPrincipalID != target.ID {
		return UserProfileView{}, ErrForbidden
	}

	if err := s.avatarStore.Delete(ctx, UserAvatarKey(target.ID)); err != nil {
		return UserProfileView{}, err
	}

	profile, err := s.store.GetUserProfile(ctx, tenantID, target.ID)
	if err == nil {
		profile.AvatarURL = ""
		profile.UpdatedAt = s.now().UTC()
		if upsertErr := s.store.UpsertUserProfile(ctx, profile); upsertErr != nil {
			return UserProfileView{}, upsertErr
		}
	} else if !errors.Is(err, ErrNotFound) {
		return UserProfileView{}, err
	}
	return s.GetUserProfile(ctx, target.Username, callerPrincipalID)
}

// UploadOrgAvatar validates, sanitizes, and stores a custom avatar for an organization (org admin/owner only).
func (s *Service) UploadOrgAvatar(ctx context.Context, orgRef, callerPrincipalID string, raw []byte) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	if callerPrincipalID == "" {
		return OrganizationView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return OrganizationView{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrganizationView{}, err
	}

	obj, err := SanitizeAvatarUpload(raw)
	if err != nil {
		return OrganizationView{}, err
	}
	if err := s.avatarStore.Put(ctx, OrgAvatarKey(org.ID), obj); err != nil {
		return OrganizationView{}, err
	}

	org.AvatarURL = CustomOrgAvatarURL(orgFullPath(org), avatarVersionFromETag(obj.ETag))
	org.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateOrganization(ctx, org); err != nil {
		return OrganizationView{}, err
	}
	return s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
}

// DeleteOrgAvatar deletes an organization's custom avatar and restores the deterministic SVG fallback (org admin/owner only).
func (s *Service) DeleteOrgAvatar(ctx context.Context, orgRef, callerPrincipalID string) (OrganizationView, error) {
	tenantID, err := tenant.FromContext(ctx)
	if err != nil {
		return OrganizationView{}, err
	}
	if callerPrincipalID == "" {
		return OrganizationView{}, ErrUnauthorized
	}
	org, err := s.resolveOrganization(ctx, tenantID, orgRef)
	if err != nil {
		return OrganizationView{}, err
	}
	if err := s.requireOrgAdmin(ctx, tenantID, org.ID, callerPrincipalID); err != nil {
		return OrganizationView{}, err
	}

	if err := s.avatarStore.Delete(ctx, OrgAvatarKey(org.ID)); err != nil {
		return OrganizationView{}, err
	}

	org.AvatarURL = ""
	org.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateOrganization(ctx, org); err != nil {
		return OrganizationView{}, err
	}
	return s.buildOrganizationView(ctx, tenantID, org, callerPrincipalID)
}
