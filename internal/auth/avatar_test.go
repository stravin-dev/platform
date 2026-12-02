package auth

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"stravin.dev/platform/pkg/tenant"
)

func makeTestPNGWithAlphaAndMetadata(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 42, G: 157, B: 143, A: 128})
		}
	}
	var raw bytes.Buffer
	require.NoError(t, png.Encode(&raw, img))

	// Inject a PNG tEXt metadata chunk right before IEND to verify stripping.
	b := raw.Bytes()
	iendIdx := bytes.Index(b, []byte("IEND"))
	require.Greater(t, iendIdx, 4)
	insertAt := iendIdx - 4

	textPayload := []byte("Comment\x00SECRET_EXIF_MARKER")
	var chunk bytes.Buffer
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(textPayload)))
	chunk.Write(lenBuf[:])
	chunk.WriteString("tEXt")
	chunk.Write(textPayload)
	crc := crc32.ChecksumIEEE(append([]byte("tEXt"), textPayload...))
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc)
	chunk.Write(crcBuf[:])

	out := make([]byte, 0, len(b)+chunk.Len())
	out = append(out, b[:insertAt]...)
	out = append(out, chunk.Bytes()...)
	out = append(out, b[insertAt:]...)
	require.Contains(t, string(out), "SECRET_EXIF_MARKER")
	return out
}

func makeTestJPEGWithEXIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 224, G: 109, B: 83, A: 255})
		}
	}
	var raw bytes.Buffer
	require.NoError(t, jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}))
	b := raw.Bytes()
	require.True(t, len(b) > 2 && b[0] == 0xFF && b[1] == 0xD8)

	// Inject an APP1 EXIF segment right after SOI (FF D8).
	exifData := []byte("Exif\x00\x00SECRET_GPS_COORDS")
	segLen := uint16(len(exifData) + 2)
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, 0xE1})
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], segLen)
	seg.Write(lenBuf[:])
	seg.Write(exifData)

	out := make([]byte, 0, len(b)+seg.Len())
	out = append(out, b[:2]...)
	out = append(out, seg.Bytes()...)
	out = append(out, b[2:]...)
	require.Contains(t, string(out), "SECRET_GPS_COORDS")
	return out
}

// makeTestLosslessWebPWithAlpha returns a valid 1x1 VP8L lossless WebP image with semi-transparent alpha (RGBA 42,157,143,128).
func makeTestLosslessWebPWithAlpha() []byte {
	// VP8L bitstream for 1x1 image with alpha_is_used=1, single literal pixel (G=157, R=42, B=143, A=128):
	// Signature: 0x2f
	// Header 32-bit LE: width-1=0 (14b), height-1=0 (14b), alpha=1 (1b), version=0 (3b) => 0x10000000
	// Bitstream (LSB-first):
	//   transform_present = 0 (1b)
	//   color_cache_present = 0 (1b)
	//   use_meta_prefix = 0 (1b)
	//   5 prefix code groups (G, R, B, A, Dist), each simple 1-symbol code:
	//     is_simple = 1 (1b), num_symbols-1 = 0 (1b), is_first_8bits = 1 (1b), symbol (8b)
	//   G=157, R=42, B=143, A=128, Dist=0 (is_first_8bits=0 -> 1b symbol 0)
	//   Then 0 bits for the 1 pixel because every prefix tree has 1 symbol!
	var bitBuf uint64
	var bitCount uint
	var stream []byte
	pushBits := func(val uint64, n uint) {
		bitBuf |= val << bitCount
		bitCount += n
		for bitCount >= 8 {
			stream = append(stream, byte(bitBuf&0xFF))
			bitBuf >>= 8
			bitCount -= 8
		}
	}
	pushBits(0, 1) // no transforms
	pushBits(0, 1) // no color cache
	pushBits(0, 1) // no meta prefix
	for _, sym := range []uint64{157, 42, 143, 128} {
		pushBits(1, 1)   // simple code
		pushBits(0, 1)   // 1 symbol
		pushBits(1, 1)   // 8-bit symbol
		pushBits(sym, 8) // symbol value
	}
	// Distance prefix code: simple 1-symbol code with 1-bit symbol 0
	pushBits(1, 1)
	pushBits(0, 1)
	pushBits(0, 1)
	pushBits(0, 1)
	if bitCount > 0 {
		stream = append(stream, byte(bitBuf&0xFF))
	}

	vp8l := make([]byte, 0, 5+len(stream))
	vp8l = append(vp8l, 0x2f)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], 1<<28) // 1x1, alpha_is_used=1, version=0
	vp8l = append(vp8l, hdr[:]...)
	vp8l = append(vp8l, stream...)

	chunkSize := uint32(len(vp8l))
	paddedVP8L := append([]byte(nil), vp8l...)
	if len(paddedVP8L)%2 == 1 {
		paddedVP8L = append(paddedVP8L, 0)
	}
	riffSize := uint32(4 + 8 + len(paddedVP8L))

	var out bytes.Buffer
	out.WriteString("RIFF")
	var sizeBuf [4]byte
	binary.LittleEndian.PutUint32(sizeBuf[:], riffSize)
	out.Write(sizeBuf[:])
	out.WriteString("WEBP")
	out.WriteString("VP8L")
	binary.LittleEndian.PutUint32(sizeBuf[:], chunkSize)
	out.Write(sizeBuf[:])
	out.Write(paddedVP8L)
	return out.Bytes()
}

func makePNGDecompressionBombHeader() []byte {
	// Valid PNG signature + IHDR claiming 8192x8192 pixels (exceeds MaxAvatarDimension=4096).
	var buf bytes.Buffer
	buf.Write(pngMagic)
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], 8192)
	binary.BigEndian.PutUint32(ihdr[4:8], 8192)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // RGBA
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], 13)
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr[:]...))
	var crcBuf [4]byte
	binary.BigEndian.PutUint32(crcBuf[:], crc)
	buf.Write(crcBuf[:])
	return buf.Bytes()
}

func TestAvatarGradientMeshGeneratorDeterminismAndDistinctness(t *testing.T) {
	gen := GradientMeshGenerator{}

	a1 := gen.Generate(UserAvatarSeed("alice"))
	a2 := gen.Generate(UserAvatarSeed("alice"))
	b1 := gen.Generate(UserAvatarSeed("bob"))
	org1 := gen.Generate(OrgAvatarSeed("hello/world"))
	org2 := gen.Generate(OrgAvatarSeed("hello/other"))

	require.Equal(t, AvatarSVGContentType, a1.ContentType)
	require.False(t, a1.Custom)
	require.Equal(t, a1.Data, a2.Data, "same seed must produce byte-identical SVG")
	require.Equal(t, a1.ETag, a2.ETag)
	require.NotEqual(t, a1.Data, b1.Data, "different user seeds must produce distinct SVGs")
	require.NotEqual(t, org1.Data, org2.Data, "different org full_paths must produce distinct SVGs")

	svg := string(a1.Data)
	require.True(t, strings.HasPrefix(svg, "<svg "))
	require.Contains(t, svg, "<radialGradient")
	require.NotContains(t, strings.ToLower(svg), "<script")
	require.NotContains(t, strings.ToLower(svg), "foreignobject")
	require.NotContains(t, strings.ToLower(svg), "xlink:href")
}

func TestAvatarSanitizeUploadFormatsMetadataAlphaAndSecurity(t *testing.T) {
	t.Run("PNG preserves alpha and strips tEXt metadata", func(t *testing.T) {
		raw := makeTestPNGWithAlphaAndMetadata(t)
		obj, err := SanitizeAvatarUpload(raw)
		require.NoError(t, err)
		require.Equal(t, "image/png", obj.ContentType)
		require.NotEmpty(t, obj.ETag)
		require.NotContains(t, string(obj.Data), "SECRET_EXIF_MARKER")

		decoded, err := png.Decode(bytes.NewReader(obj.Data))
		require.NoError(t, err)
		_, _, _, a := decoded.At(0, 0).RGBA()
		require.Equal(t, uint32(128*257), a, "semi-transparent alpha must be preserved")
	})

	t.Run("JPEG strips EXIF APP1 metadata", func(t *testing.T) {
		raw := makeTestJPEGWithEXIF(t)
		obj, err := SanitizeAvatarUpload(raw)
		require.NoError(t, err)
		require.Equal(t, "image/jpeg", obj.ContentType)
		require.NotContains(t, string(obj.Data), "SECRET_GPS_COORDS")
		require.NotContains(t, string(obj.Data), "Exif")
	})

	t.Run("WebP decodes pure-Go and re-encodes to PNG preserving alpha", func(t *testing.T) {
		raw := makeTestLosslessWebPWithAlpha()
		obj, err := SanitizeAvatarUpload(raw)
		require.NoError(t, err)
		require.Equal(t, "image/png", obj.ContentType)

		decoded, err := png.Decode(bytes.NewReader(obj.Data))
		require.NoError(t, err)
		px, ok := color.NRGBAModel.Convert(decoded.At(0, 0)).(color.NRGBA)
		require.True(t, ok)
		require.Equal(t, color.NRGBA{R: 42, G: 157, B: 143, A: 128}, px, "WebP alpha must be preserved in re-encoded PNG")
	})

	t.Run("Rejects oversized payload (> 1 MiB)", func(t *testing.T) {
		oversized := make([]byte, MaxAvatarUploadBytes+1)
		copy(oversized, pngMagic)
		_, err := SanitizeAvatarUpload(oversized)
		require.Error(t, err)
		require.True(t, errors.Is(err, ErrPayloadTooLarge))
	})

	t.Run("Rejects spoofed/invalid formats (SVG, HTML, GIF, EXE)", func(t *testing.T) {
		cases := []struct {
			name string
			data []byte
		}{
			{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
			{"html", []byte(`<!doctype html><html><body>hi</body></html>`)},
			{"gif", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")},
			{"exe", []byte("MZ\x90\x00\x03\x00\x00\x00")},
			{"corrupt png", append(append([]byte(nil), pngMagic...), []byte("not-a-real-png")...)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := SanitizeAvatarUpload(tc.data)
				require.Error(t, err)
				require.True(t, errors.Is(err, ErrInvalidInput))
			})
		}
	})

	t.Run("Rejects decompression bomb dimensions before full decode", func(t *testing.T) {
		bomb := makePNGDecompressionBombHeader()
		_, err := SanitizeAvatarUpload(bomb)
		require.Error(t, err)
		require.True(t, errors.Is(err, ErrInvalidInput))
		require.Contains(t, err.Error(), "dimensions")
	})
}

func TestAvatarS3ObjectStorePathStyleSigV4(t *testing.T) {
	var (
		mu             sync.Mutex
		bucketCreated  bool
		objects        = make(map[string]AvatarObject)
		lastAuthHeader string
	)
	fakeFloci := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		lastAuthHeader = r.Header.Get("Authorization")

		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/stravin-avatars":
			bucketCreated = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/stravin-avatars/"):
			key := strings.TrimPrefix(r.URL.Path, "/stravin-avatars/")
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			objects[key] = AvatarObject{
				Data:        body,
				ContentType: r.Header.Get("Content-Type"),
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/stravin-avatars/"):
			key := strings.TrimPrefix(r.URL.Path, "/stravin-avatars/")
			obj, ok := objects[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", obj.ContentType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(obj.Data)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/stravin-avatars/"):
			key := strings.TrimPrefix(r.URL.Path, "/stravin-avatars/")
			delete(objects, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeFloci.Close()

	store, err := NewS3AvatarObjectStore(S3AvatarStoreConfig{
		Endpoint:       fakeFloci.URL,
		Bucket:         "stravin-avatars",
		Region:         "us-east-1",
		AccessKey:      "test",
		SecretKey:      "test",
		ForcePathStyle: true,
		HTTPClient:     fakeFloci.Client(),
	})
	require.NoError(t, err)

	ctx := context.Background()
	_, err = store.Get(ctx, "avatars/users/u1")
	require.True(t, errors.Is(err, ErrNotFound))

	pngBytes := makeTestPNGWithAlphaAndMetadata(t)
	obj, err := SanitizeAvatarUpload(pngBytes)
	require.NoError(t, err)
	require.NoError(t, store.Put(ctx, "avatars/users/u1", obj))

	mu.Lock()
	require.True(t, bucketCreated)
	require.Contains(t, lastAuthHeader, "AWS4-HMAC-SHA256 Credential=test/")
	mu.Unlock()

	got, err := store.Get(ctx, "avatars/users/u1")
	require.NoError(t, err)
	require.Equal(t, "image/png", got.ContentType)
	require.Equal(t, obj.Data, got.Data)

	require.NoError(t, store.Delete(ctx, "avatars/users/u1"))
	_, err = store.Get(ctx, "avatars/users/u1")
	require.True(t, errors.Is(err, ErrNotFound))
}

func TestAvatarHTTPUserAndOrgLifecycleRBACAndCaching(t *testing.T) {
	avatarStore := NewMemoryAvatarObjectStore()
	svc, err := NewService(ServiceConfig{AvatarStore: avatarStore})
	require.NoError(t, err)
	h := NewHTTPHandler(svc, false)

	ctx := tenant.WithTenant(context.Background(), "t-avatar")
	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)
	bob, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "bob",
		Email:    "bob@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)

	aliceLogin, err := svc.LoginWithPassword(ctx, "alice", "correct-horse-battery-staple", 0)
	require.NoError(t, err)
	bobLogin, err := svc.LoginWithPassword(ctx, "bob", "correct-horse-battery-staple", 0)
	require.NoError(t, err)

	// 1. Default generated user avatar SVG + ETag + 304 + security headers.
	req := httptest.NewRequest(http.MethodGet, "/v1/avatars/users/alice", nil)
	req.Header.Set(tenant.HeaderName, "t-avatar")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, AvatarSVGContentType, rec.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	require.Equal(t, AvatarCSPHeader, rec.Header().Get("Content-Security-Policy"))
	require.Equal(t, AvatarGeneratedCacheControl, rec.Header().Get("Cache-Control"))
	svgBefore := rec.Body.Bytes()
	etagBefore := rec.Header().Get("ETag")
	require.NotEmpty(t, etagBefore)

	// Conditional If-None-Match -> 304 Not Modified.
	req304 := httptest.NewRequest(http.MethodGet, "/v1/avatars/users/alice", nil)
	req304.Header.Set(tenant.HeaderName, "t-avatar")
	req304.Header.Set("If-None-Match", etagBefore)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	require.Equal(t, http.StatusNotModified, rec304.Code)
	require.Empty(t, rec304.Body.Bytes())

	// 2. Display name change MUST NOT alter generated avatar SVG.
	newDisplay := "Alice Totally Renamed"
	profView, err := svc.UpdateUserProfile(ctx, "alice", alice.ID, UpdateUserProfileRequest{DisplayName: &newDisplay})
	require.NoError(t, err)
	require.Equal(t, "/api/v1/avatars/users/alice", profView.AvatarURL)

	reqAfterRename := httptest.NewRequest(http.MethodGet, "/v1/avatars/users/alice", nil)
	reqAfterRename.Header.Set(tenant.HeaderName, "t-avatar")
	recAfterRename := httptest.NewRecorder()
	h.ServeHTTP(recAfterRename, reqAfterRename)
	require.Equal(t, http.StatusOK, recAfterRename.Code)
	require.Equal(t, svgBefore, recAfterRename.Body.Bytes(), "display name change must not alter generated SVG")

	// 3. RBAC / IDOR enforcement on user avatar upload & delete.
	pngBytes := makeTestPNGWithAlphaAndMetadata(t)

	// Unauthenticated -> 401
	unauthReq := httptest.NewRequest(http.MethodPut, "/v1/users/alice/avatar", bytes.NewReader(pngBytes))
	unauthReq.Header.Set(tenant.HeaderName, "t-avatar")
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)
	require.Equal(t, http.StatusUnauthorized, unauthRec.Code)

	// Bob attempting to overwrite Alice's avatar -> 403
	idorReq := httptest.NewRequest(http.MethodPut, "/v1/users/alice/avatar", bytes.NewReader(pngBytes))
	idorReq.Header.Set(tenant.HeaderName, "t-avatar")
	idorReq.Header.Set("Authorization", "Bearer "+bobLogin.SessionSecret)
	idorRec := httptest.NewRecorder()
	h.ServeHTTP(idorRec, idorReq)
	require.Equal(t, http.StatusForbidden, idorRec.Code)

	// Bob attempting to delete Alice's avatar -> 403
	idorDel := httptest.NewRequest(http.MethodDelete, "/v1/users/alice/avatar", nil)
	idorDel.Header.Set(tenant.HeaderName, "t-avatar")
	idorDel.Header.Set("Authorization", "Bearer "+bobLogin.SessionSecret)
	idorDelRec := httptest.NewRecorder()
	h.ServeHTTP(idorDelRec, idorDel)
	require.Equal(t, http.StatusForbidden, idorDelRec.Code)

	// 4. Alice uploads PNG via multipart/form-data.
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("file", "avatar.png")
	require.NoError(t, err)
	_, err = fw.Write(pngBytes)
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	upReq := httptest.NewRequest(http.MethodPut, "/v1/users/alice/avatar", &mp)
	upReq.Header.Set(tenant.HeaderName, "t-avatar")
	upReq.Header.Set("Authorization", "Bearer "+aliceLogin.SessionSecret)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	h.ServeHTTP(upRec, upReq)
	require.Equal(t, http.StatusOK, upRec.Code)

	var updatedProf UserProfileView
	require.NoError(t, json.Unmarshal(upRec.Body.Bytes(), &updatedProf))
	require.True(t, strings.HasPrefix(updatedProf.AvatarURL, "/api/v1/avatars/users/alice?v="))
	firstVersionURL := updatedProf.AvatarURL

	// Serving now returns custom PNG with 86400 cache-control.
	customGet := httptest.NewRequest(http.MethodGet, "/v1/avatars/users/alice", nil)
	customGet.Header.Set(tenant.HeaderName, "t-avatar")
	customRec := httptest.NewRecorder()
	h.ServeHTTP(customRec, customGet)
	require.Equal(t, http.StatusOK, customRec.Code)
	require.Equal(t, "image/png", customRec.Header().Get("Content-Type"))
	require.Equal(t, AvatarCustomCacheControl, customRec.Header().Get("Cache-Control"))
	require.Equal(t, AvatarCSPHeader, customRec.Header().Get("Content-Security-Policy"))
	require.Equal(t, "nosniff", customRec.Header().Get("X-Content-Type-Options"))

	// 5. Re-uploading JPEG overwrites prior object in store (still only 1 object).
	jpegBytes := makeTestJPEGWithEXIF(t)
	reupReq := httptest.NewRequest(http.MethodPut, "/v1/users/alice/avatar", bytes.NewReader(jpegBytes))
	reupReq.Header.Set(tenant.HeaderName, "t-avatar")
	reupReq.Header.Set("Authorization", "Bearer "+aliceLogin.SessionSecret)
	reupReq.Header.Set("Content-Type", "image/jpeg")
	reupRec := httptest.NewRecorder()
	h.ServeHTTP(reupRec, reupReq)
	require.Equal(t, http.StatusOK, reupRec.Code)

	var overwrittenProf UserProfileView
	require.NoError(t, json.Unmarshal(reupRec.Body.Bytes(), &overwrittenProf))
	require.True(t, strings.HasPrefix(overwrittenProf.AvatarURL, "/api/v1/avatars/users/alice?v="))
	require.NotEqual(t, firstVersionURL, overwrittenProf.AvatarURL)

	avatarStore.mu.RLock()
	require.Len(t, avatarStore.objects, 1, "re-upload must overwrite prior single object")
	avatarStore.mu.RUnlock()

	// 6. Delete removes object and immediately falls back to generated SVG.
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/users/alice/avatar", nil)
	delReq.Header.Set(tenant.HeaderName, "t-avatar")
	delReq.Header.Set("Authorization", "Bearer "+aliceLogin.SessionSecret)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	require.Equal(t, http.StatusOK, delRec.Code)

	var deletedProf UserProfileView
	require.NoError(t, json.Unmarshal(delRec.Body.Bytes(), &deletedProf))
	require.Equal(t, "/api/v1/avatars/users/alice", deletedProf.AvatarURL)

	fallbackGet := httptest.NewRequest(http.MethodGet, "/v1/avatars/users/alice", nil)
	fallbackGet.Header.Set(tenant.HeaderName, "t-avatar")
	fallbackRec := httptest.NewRecorder()
	h.ServeHTTP(fallbackRec, fallbackGet)
	require.Equal(t, http.StatusOK, fallbackRec.Code)
	require.Equal(t, AvatarSVGContentType, fallbackRec.Header().Get("Content-Type"))
	require.Equal(t, svgBefore, fallbackRec.Body.Bytes())

	// 7. Nested Organization avatars (hello/world) + org admin RBAC.
	rootOrg, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "hello",
		DisplayName: "Hello",
	})
	require.NoError(t, err)
	childOrg, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "world",
		ParentID:    rootOrg.ID,
		DisplayName: "World",
	})
	require.NoError(t, err)
	require.Equal(t, "/api/v1/avatars/orgs/hello%2Fworld", childOrg.AvatarURL)

	// Add bob as regular read member (non-admin).
	_, err = svc.UpsertOrgMembership(ctx, alice.ID, "hello", bob.Username, RoleRead, MembershipVisibilityPublic)
	require.NoError(t, err)

	escapedOrg := url.PathEscape("hello/world")

	// Default generated org SVG.
	orgGet := httptest.NewRequest(http.MethodGet, "/v1/avatars/orgs/"+escapedOrg, nil)
	orgGet.Header.Set(tenant.HeaderName, "t-avatar")
	orgRec := httptest.NewRecorder()
	h.ServeHTTP(orgRec, orgGet)
	require.Equal(t, http.StatusOK, orgRec.Code)
	require.Equal(t, AvatarSVGContentType, orgRec.Header().Get("Content-Type"))
	orgSVG := orgRec.Body.Bytes()

	// Non-admin bob rejected with 403.
	bobOrgUp := httptest.NewRequest(http.MethodPut, "/v1/orgs/"+escapedOrg+"/avatar", bytes.NewReader(pngBytes))
	bobOrgUp.Header.Set(tenant.HeaderName, "t-avatar")
	bobOrgUp.Header.Set("Authorization", "Bearer "+bobLogin.SessionSecret)
	bobOrgUpRec := httptest.NewRecorder()
	h.ServeHTTP(bobOrgUpRec, bobOrgUp)
	require.Equal(t, http.StatusForbidden, bobOrgUpRec.Code)

	// Owner alice uploads custom org avatar.
	aliceOrgUp := httptest.NewRequest(http.MethodPut, "/v1/orgs/"+escapedOrg+"/avatar", bytes.NewReader(pngBytes))
	aliceOrgUp.Header.Set(tenant.HeaderName, "t-avatar")
	aliceOrgUp.Header.Set("Authorization", "Bearer "+aliceLogin.SessionSecret)
	aliceOrgUpRec := httptest.NewRecorder()
	h.ServeHTTP(aliceOrgUpRec, aliceOrgUp)
	require.Equal(t, http.StatusOK, aliceOrgUpRec.Code)

	var updatedOrg OrganizationView
	require.NoError(t, json.Unmarshal(aliceOrgUpRec.Body.Bytes(), &updatedOrg))
	require.True(t, strings.HasPrefix(updatedOrg.AvatarURL, "/api/v1/avatars/orgs/hello%2Fworld?v="))

	// Public directory reflects custom org avatar URL and default user avatar URL.
	dir, err := svc.GetPublicDirectory(ctx, 30)
	require.NoError(t, err)
	var foundChild bool
	for _, o := range dir.Organizations {
		if o.FullPath == "hello/world" {
			foundChild = true
			require.Equal(t, updatedOrg.AvatarURL, o.AvatarURL)
		}
	}
	require.True(t, foundChild)
	for _, u := range dir.Users {
		require.NotEmpty(t, u.AvatarURL)
	}

	// Delete org avatar -> falls back to generated SVG.
	aliceOrgDel := httptest.NewRequest(http.MethodDelete, "/v1/orgs/"+escapedOrg+"/avatar", nil)
	aliceOrgDel.Header.Set(tenant.HeaderName, "t-avatar")
	aliceOrgDel.Header.Set("Authorization", "Bearer "+aliceLogin.SessionSecret)
	aliceOrgDelRec := httptest.NewRecorder()
	h.ServeHTTP(aliceOrgDelRec, aliceOrgDel)
	require.Equal(t, http.StatusOK, aliceOrgDelRec.Code)

	orgFallback := httptest.NewRequest(http.MethodGet, "/v1/avatars/orgs/"+escapedOrg, nil)
	orgFallback.Header.Set(tenant.HeaderName, "t-avatar")
	orgFallbackRec := httptest.NewRecorder()
	h.ServeHTTP(orgFallbackRec, orgFallback)
	require.Equal(t, http.StatusOK, orgFallbackRec.Code)
	require.Equal(t, AvatarSVGContentType, orgFallbackRec.Header().Get("Content-Type"))
	require.Equal(t, orgSVG, orgFallbackRec.Body.Bytes())
}

func TestPersonalOrgMirrorsOwnerUserAvatar(t *testing.T) {
	avatarStore := NewMemoryAvatarObjectStore()
	svc, err := NewService(ServiceConfig{AvatarStore: avatarStore})
	require.NoError(t, err)

	ctx := tenant.WithTenant(context.Background(), "t-personal-avatar")
	alice, err := svc.CreatePrincipal(ctx, CreatePrincipalRequest{
		Username: "alice",
		Email:    "alice@stravin.dev",
		Password: "correct-horse-battery-staple",
	})
	require.NoError(t, err)

	// 1. Default personal org mirrors user's default avatar URL and generated SVG asset.
	personalOrg, err := svc.GetOrganization(ctx, "alice", alice.ID)
	require.NoError(t, err)
	require.True(t, personalOrg.IsPersonal)
	require.Equal(t, "/api/v1/avatars/users/alice", personalOrg.AvatarURL)

	userAsset, err := svc.GetUserAvatar(ctx, "alice")
	require.NoError(t, err)
	orgAsset, err := svc.GetOrgAvatar(ctx, "alice")
	require.NoError(t, err)
	require.Equal(t, userAsset.Data, orgAsset.Data)
	require.Equal(t, userAsset.ETag, orgAsset.ETag)

	// 2. Uploading a custom user avatar is mirrored by the personal org view and avatar endpoint.
	pngBytes := makeTestPNGWithAlphaAndMetadata(t)
	updatedUser, err := svc.UploadUserAvatar(ctx, "alice", alice.ID, pngBytes)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(updatedUser.AvatarURL, "/api/v1/avatars/users/alice?v="))

	personalOrgAfterUpload, err := svc.GetOrganization(ctx, "alice", alice.ID)
	require.NoError(t, err)
	require.True(t, personalOrgAfterUpload.IsPersonal)
	require.Equal(t, updatedUser.AvatarURL, personalOrgAfterUpload.AvatarURL)

	customUserAsset, err := svc.GetUserAvatar(ctx, "alice")
	require.NoError(t, err)
	customOrgAsset, err := svc.GetOrgAvatar(ctx, "alice")
	require.NoError(t, err)
	require.Equal(t, customUserAsset.Data, customOrgAsset.Data)
	require.Equal(t, customUserAsset.ContentType, customOrgAsset.ContentType)

	// 3. Deleting custom user avatar reverts personal org back to default user avatar URL.
	revertedUser, err := svc.DeleteUserAvatar(ctx, "alice", alice.ID)
	require.NoError(t, err)
	require.Equal(t, "/api/v1/avatars/users/alice", revertedUser.AvatarURL)

	personalOrgAfterDelete, err := svc.GetOrganization(ctx, "alice", alice.ID)
	require.NoError(t, err)
	require.True(t, personalOrgAfterDelete.IsPersonal)
	require.Equal(t, "/api/v1/avatars/users/alice", personalOrgAfterDelete.AvatarURL)

	// 4. Regular non-personal organization still uses org avatar URL.
	regularOrg, err := svc.CreateOrganization(ctx, alice.ID, CreateOrganizationRequest{
		Slug:        "acme",
		DisplayName: "Acme Corp",
	})
	require.NoError(t, err)
	require.False(t, regularOrg.IsPersonal)
	require.Equal(t, "/api/v1/avatars/orgs/acme", regularOrg.AvatarURL)
}
