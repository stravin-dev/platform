export const stravinPalette = {
  basalt950: "#0E1116",
  slate900: "#161B22",
  slate800: "#252D38",
  slate400: "#93A0B0",
  limestone50: "#F7F6F2",
  limestone100: "#EAE7DF",
  limestone200: "#D5D0C5",
  ink900: "#14181F",
  ink500: "#525C68",
  glacierMint: "#64C5B9",
  strataTeal: "#2A9D8F",
  abyssTeal: "#1C6E66",
  rivetTerracotta: "#E06D53",
  rivetTerracottaDark: "#B0422A",
  blueprintBlue: "#5B8DEF",
  ochreAmber: "#D4A34B",
  forgedSteel: "#7A8B99",
} as const;

export {
  ApiError,
  CSRF_COOKIE_NAME,
  CSRF_HEADER_NAME,
  StravinApiClient,
  apiClient,
  readCsrfCookie,
  type BackendDiffFile,
  type BackendDiffHunk,
  type BackendDiffLine,
  type BackendDiffResponse,
  type CommitSignature,
  type CreatePATResponse,
  type GPGPublicKey,
  type InlineComment,
  type LoginResponse,
  type MergePRResult,
  type PRState,
  type PRReviewerKind,
  type PRReviewer,
  type PRAssignee,
  type RepoLabel,
  type AssignableUser,
  type AssignableTeam,
  type RepoAssignableResponse,
  type RepoLabelsResponse,
  type PasskeyBeginResponse,
  type PasskeyCredential,
  type PersonalAccessToken,
  type Principal,
  type PullRequest,
  type PullRequestDetailResponse,
  type PullRequestDiffOptions,
  type RecentPullRequest,
  type PublicOrganizationSummary,
  type PublicUserSummary,
  type DashboardResponse,
  type SearchCategory,
  type ParsedSearchQualifiers,
  type UnifiedSearchCounts,
  type SearchCommit,
  type SearchOrganization,
  type UnifiedSearchResponse,
  type RequestOptions,
  type ReviewDecision,
  type ReviewItem,
  type SSHPublicKey,
  type SessionInfo,
  type SessionUser,
  type SignatureStatus,
  type StackMergeMode,
  type RunStatus,
  type JobStatus,
  type RunConclusion,
  type WorkflowRun,
  type WorkflowJob,
  type LogChunk,
  type RunArtifact,
  type QueuePriority,
  type QueueEntryState,
  type BatchState,
  type RequiredCheck,
  type BranchPolicy,
  type MergeQueueEntry,
  type SpeculativeBatch,
  type QueueStatus,
  type UnmetRequirement,
  type PolicyEvaluationResult,
  type RulesetScopeType,
  type RulesetCategory,
  type RulesetEnforcement,
  type RuleResult,
  type EnforcedResult,
  type ShadowResult,
  type GateRuleType,
  type RuleUnmetRequirement,
  type IgnoredApproval,
  type QualifyingApprover,
  type ViewerBypassAuthority,
  type EvaluatedRuleResult,
  type EvaluatedRulesetResult,
  type CollapsedRequirement,
  type RulesetEvaluationOutcome,
  type EvaluatePRPoliciesInput,
  type ExecuteGateMergeInput,
  type GateMergeResult,
  type WebhookEndpoint,
  type CreateWebhookEndpointResult,
  type WebhookDelivery,
  type WebhookDLQEntry,
  type NotificationChannelKind,
  type NotificationLevel,
  type DigestCadence,
  type InboxItemState,
  type QuietHours,
  type NotificationPreferences,
  type NotificationInboxItem,
  type NotificationInboxResponse,
  type IndexFreshness,
  type SearchMatchLine,
  type CodeSearchHit,
  type CodeSearchResponse,
  type SymbolHoverResponse,
  type SymbolLocation,
  type SymbolDefinitionResponse,
  type SSOProvider,
  type UpsertSSOProviderInput,
  type BeginSSOLoginResponse,
  type SCIMTokenInfo,
  type CreateSCIMTokenResponse,
  type MembershipVisibility,
  type OrgRole,
  type UserOrgSummary,
  type UserProfileView,
  type UpdateUserProfileInput,
  type FollowResult,
  type ContributionDayView,
  type UserContributionsView,
  type OrganizationView,
  type CreateOrganizationInput,
  type MoveOrganizationInput,
  type OrgResolveResult,
  type ResolvePathResult,
  type UpdateOrganizationInput,
  type OrgMemberView,
  type OrgMembership,
  type OrgInvitationStatus,
  type OrgInvitation,
  type CreateOrgInvitationInput,
  type AcceptOrgInvitationResult,
  type OrgTeamView,
  type OrgTeamMemberView,
  type CreateOrgTeamInput,
  type UpdateOrgTeamInput,
  type TeamTargetType,
  type TeamRoleBinding,
  type CreateTeamRoleBindingInput,
  type PermissionProvenanceEntry,
  type PermissionProvenance,
  type RepoVisibility,
  type RepoOwnerType,
  type RepoCIStatus,
  type RepositoryItem,
  type CreateRepositoryInput,
  type UpdateRepositoryInput,
  type CloneURLs,
  type CreateRepositoryResponse,
  type LanguageBreakdown,
  type ListReposOptions,
  type RefEntry,
  type ListRefsResponse,
  type CommitSummary,
  type VerifiedCommit,
  type TreeEntryWithCommit,
  type ReadmeHint,
  type RepoOverviewResponse,
  type RepoTreeResponse,
  type RepoBlobResponse,
  type BlamePullRequest,
  type BlameCommit,
  type BlameHunk,
  type RepoBlameResponse,
  type RepoReadmeResponse,
  type RepoCommitsResponse,
  type GetRepoCommitsOptions,
  type ResolvedRefPath,
} from "./api";

export {
  buildCodePath,
  buildCommitPath,
  buildCommitsPath,
  encodePathSegments,
  resolveRefAndPath,
  shortenRefName,
  splitRepoSlug,
} from "./refUrl";

export {
  REPO_REF_STORAGE_KEY,
  clearPersistedRepoRef,
  clearPersistedRepoRefs,
  getPersistedRepoRef,
  setPersistedRepoRef,
  subscribePersistedRepoRefs,
  usePersistedRepoRef,
} from "./repoRefStore";

export {
  AlertBanner,
  type AlertBannerProps,
  type AlertBannerVariant,
} from "./AlertBanner";

export {
  DropdownMenu,
  type DropdownMenuItem,
  type DropdownMenuProps,
} from "./DropdownMenu";

export {
  FilterSidebar,
  TwoColumnFilterLayout,
  type FilterSidebarGroup,
  type FilterSidebarItem,
  type FilterSidebarProps,
  type TwoColumnFilterLayoutProps,
} from "./FilterSidebar";

export {
  CommitShaActions,
  type CommitShaActionsProps,
} from "./CommitShaActions";

export {
  CopyButton,
  DEFAULT_COPY_TIMEOUT_MS,
  useCopyToClipboard,
  type CopyButtonProps,
  type UseCopyToClipboardResult,
} from "./CopyButton";

export {
  ALLOWED_AVATAR_MIME_TYPES,
  AVATAR_ACCEPT_ATTR,
  Avatar,
  AvatarUploader,
  MAX_AVATAR_BYTES,
  defaultAvatarUrl,
  hasCustomAvatarVersion,
  isSafeAvatarSrc,
  validateAvatarFile,
  type AvatarKind,
  type AvatarProps,
  type AvatarSize,
  type AvatarUploaderProps,
} from "./Avatar";

export {
  AuthModal,
  AuthProvider,
  useAuth,
  useOptionalAuth,
  type AuthContextValue,
  type AuthModalProps,
  type AuthProviderProps,
  type OpenAuthModalOptions,
} from "./auth";

export {
  Badge,
  Button,
  EmptyState,
  Panel,
  ResponsiveDrawer,
  StravinMark,
  VerifiedBadge,
  type BadgeProps,
  type BadgeVariant,
  type ButtonProps,
  type ButtonSize,
  type ButtonVariant,
  type EmptyStateProps,
  type PanelProps,
  type ResponsiveDrawerProps,
  type VerifiedBadgeProps,
} from "./components";

export {
  ConventionalTitle,
  parseConventionalCommitTitle,
  type ConventionalCommitType,
  type ConventionalTitleProps,
  type ParsedConventionalCommitTitle,
} from "./ConventionalTitle";

export {
  HighlightedSearchInput,
  HighlightedSearchQuery,
  SEARCH_QUALIFIER_KEYS,
  tokenizeSearchQuery,
  type HighlightedSearchInputProps,
  type HighlightedSearchQueryProps,
  type SearchQualifierKey,
  type SearchQueryToken,
} from "./HighlightedSearchInput";

export {
  MergeCommitIcon,
  isMergeCommit,
  resolveCommitDisplayMessage,
  type CommitDisplayMessage,
  type CommitDisplayMessageInput,
  type MergeCommitIconProps,
  type MergeCommitLike,
} from "./MergeCommitIcon";

export {
  ListCard,
  SearchFilterBar,
  SectionHeader,
  type ListCardProps,
  type SearchFilterBarProps,
  type SectionHeaderProps,
} from "./ListPrimitives";

export {
  ModalDialog,
  type ModalDialogPlacement,
  type ModalDialogProps,
  type ModalDialogSize,
  type ModalDialogTitleVariant,
} from "./ModalDialog";

export {
  NotificationBell,
  type NotificationBellProps,
} from "./notifications";

export {
  OrgPathLabel,
  type OrgPathLabelProps,
} from "./OrgPathLabel";

export {
  SelectMenu,
  type SelectMenuOption,
  type SelectMenuProps,
} from "./SelectMenu";

export {
  SettingsShellLayout,
  type SettingsNavSection,
  type SettingsShellLayoutProps,
} from "./SettingsShellLayout";

export {
  LabelPill,
  LabelsFilterMenu,
  collectUniqueLabels,
  isHexLabelColor,
  labelPillStyle,
  matchesAnyLabel,
  safeLabelColor,
  toggleLabelSelection,
  type LabelPillProps,
  type LabelsFilterMenuProps,
} from "./LabelsFilterMenu";

export {
  THEME_STORAGE_KEY,
  ThemeProvider,
  ThemeToggle,
  applyThemeToDocument,
  getSystemPrefersDark,
  initTheme,
  isThemePreference,
  nextThemePreference,
  readStoredThemePreference,
  resolveTheme,
  useTheme,
  writeStoredThemePreference,
  type ResolvedTheme,
  type ThemeContextValue,
  type ThemePreference,
  type ThemeProviderProps,
  type ThemeToggleProps,
} from "./theme";

export {
  base64UrlToUint8Array,
  isWebAuthnSupported,
  runPasskeyLogin,
  runPasskeyRegistration,
  uint8ArrayToBase64Url,
} from "./webauthn";

export {
  MARKDOWN_ALERT_TYPES,
  MarkdownAlert,
  matchMarkdownAlertMarker,
  parseMarkdownAlertType,
  type MarkdownAlertProps,
  type MarkdownAlertType,
} from "./MarkdownAlert";

export {
  MarkdownContent,
  isSafeMarkdownHref,
  type MarkdownContentProps,
} from "./MarkdownContent";

export {
  MarkdownEditor,
  type MarkdownEditorMode,
  type MarkdownEditorProps,
} from "./MarkdownEditor";

export {
  UnderlineTabs,
  type UnderlineTabItem,
  type UnderlineTabsProps,
} from "./UnderlineTabs";

export {
  DOCUMENT_TITLE_SEPARATOR,
  DOCUMENT_TITLE_SUFFIX,
  formatDocumentTitle,
  useDocumentTitle,
} from "./useDocumentTitle";
