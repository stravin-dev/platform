export const CSRF_COOKIE_NAME = "stravin_csrf";
export const CSRF_HEADER_NAME = "X-CSRF-Token";

const MUTATING_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);

export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export interface SessionUser {
  authenticated: boolean;
  session_id?: string;
  tenant_id?: string;
  user_id?: string;
  username?: string;
  email?: string;
  role?: string;
  expires_at?: string;
  csrf_token?: string;
}

export interface Principal {
  id: string;
  tenant_id: string;
  username: string;
  email: string;
  email_verified: boolean;
  active: boolean;
  rev_epoch: number;
  created_at: string;
  updated_at: string;
}

export interface SessionInfo {
  id: string;
  tenant_id: string;
  principal_id: string;
  expires_at: string;
  revoked_at?: string;
  created_at: string;
}

export interface LoginResponse {
  principal: Principal;
  session: SessionInfo;
  csrf_token?: string;
}

export interface PasskeyBeginResponse {
  challenge: string;
  rp_id: string;
  rp_origin: string;
  expires_at: string;
  allow_credential_ids?: string[];
}

export interface PasskeyCredential {
  id: string;
  tenant_id: string;
  principal_id: string;
  credential_id: string;
  sign_count: number;
  name: string;
  created_at: string;
}

export interface SSHPublicKey {
  id: string;
  tenant_id: string;
  principal_id: string;
  title: string;
  algorithm: string;
  fingerprint: string;
  public_key_material: string;
  signing_enabled: boolean;
  created_at: string;
}

export interface GPGPublicKey {
  id: string;
  tenant_id: string;
  principal_id: string;
  key_id: string;
  fingerprint: string;
  algorithm: string;
  emails: string[];
  armored_key: string;
  created_at: string;
}

export interface PersonalAccessToken {
  id: string;
  tenant_id: string;
  principal_id: string;
  name: string;
  token_prefix: string;
  scopes: string[];
  expires_at?: string;
  revoked_at?: string;
  created_at: string;
}

export interface CreatePATResponse {
  token: PersonalAccessToken;
  plaintext_secret: string;
}

export type PRState = "OPEN" | "DRAFT" | "MERGED" | "CLOSED";
export type StackMergeMode = "FULL_STACK_ATOMIC" | "BOTTOM_UP_CASCADE";
export type ReviewDecision = "APPROVED" | "CHANGES_REQUESTED" | "COMMENTED";
export type SignatureStatus =
  | "VERIFIED"
  | "UNVERIFIED"
  | "INVALID_SIGNATURE"
  | "UNKNOWN_KEY"
  | "KEY_EXPIRED"
  | "EMAIL_MISMATCH";

export interface PullRequest {
  id: string;
  tenant_id: string;
  repo_id: string;
  number: number;
  title: string;
  description: string;
  author_id: string;
  source_branch: string;
  target_branch: string;
  head_commit_oid: string;
  base_commit_oid: string;
  object_format: string;
  state: PRState;
  stack_id?: string;
  parent_pull_request_id?: string;
  stack_position?: number;
  stack_merge_mode: StackMergeMode;
  needs_rebase: boolean;
  head_signature_status: SignatureStatus;
  created_at: string;
  updated_at: string;
}

export interface PullRequestDetailResponse {
  pull_request: PullRequest;
  stack_members: PullRequest[];
}

export interface ReviewItem {
  id: string;
  tenant_id: string;
  pull_request_id: string;
  reviewer_id: string;
  decision: ReviewDecision;
  summary: string;
  created_at: string;
}

export interface InlineComment {
  id: string;
  tenant_id: string;
  pull_request_id: string;
  thread_id: string;
  author_id: string;
  file_path: string;
  line_number: number;
  commit_oid: string;
  body: string;
  resolved: boolean;
  outdated: boolean;
  created_at: string;
}

export interface CommitSignature {
  id: string;
  tenant_id: string;
  repo_id: string;
  commit_oid: string;
  status: SignatureStatus;
  signer_principal_id?: string;
  key_fingerprint?: string;
  verified_at: string;
}

export interface BackendDiffLine {
  kind: string;
  content: string;
  old_line?: number;
  new_line?: number;
}

export interface BackendDiffHunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  header: string;
  lines: BackendDiffLine[];
}

export interface BackendDiffFile {
  path: string;
  old_path?: string;
  change_kind: string;
  mime_type: string;
  is_binary: boolean;
  old_blob_oid?: string;
  new_blob_oid?: string;
  old_size_bytes: number;
  new_size_bytes: number;
  additions: number;
  deletions: number;
  hunks: BackendDiffHunk[];
  unified_patch?: string;
  patch_truncated?: boolean;
}

export interface BackendDiffResponse {
  base_oid: string;
  head_oid: string;
  merge_base_oid?: string;
  files: BackendDiffFile[];
  next_page_token?: string;
}

export interface MergePRResult {
  merged_prs: PullRequest[];
  retargeted_prs?: PullRequest[];
  merge_mode: StackMergeMode;
}

/**
 * Reads the non-HttpOnly double-submit CSRF cookie set by stravin-web.
 */
export function readCsrfCookie(cookieSource?: string): string {
  const raw =
    cookieSource !== undefined
      ? cookieSource
      : typeof document !== "undefined"
        ? document.cookie
        : "";
  if (!raw) return "";
  for (const part of raw.split(";")) {
    const trimmed = part.trim();
    if (!trimmed) continue;
    const eq = trimmed.indexOf("=");
    if (eq < 0) continue;
    const name = trimmed.slice(0, eq).trim();
    if (name === CSRF_COOKIE_NAME) {
      return decodeURIComponent(trimmed.slice(eq + 1).trim());
    }
  }
  return "";
}

export interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  headers?: Record<string, string>;
  signal?: AbortSignal;
}

export class StravinApiClient {
  private readonly baseUrl: string;
  private readonly fetchImpl: typeof fetch;
  private cachedCsrfToken = "";

  constructor(options?: { baseUrl?: string; fetchImpl?: typeof fetch }) {
    this.baseUrl = (options?.baseUrl ?? "").replace(/\/+$/, "");
    this.fetchImpl = options?.fetchImpl ?? ((input, init) => globalThis.fetch(input, init));
  }

  setFallbackCsrfToken(token: string): void {
    if (token) this.cachedCsrfToken = token;
  }

  async request<T>(path: string, options: RequestOptions = {}): Promise<T> {
    const method = options.method ?? "GET";
    const headers: Record<string, string> = {
      Accept: "application/json",
      ...options.headers,
    };

    if (options.body !== undefined) {
      headers["Content-Type"] = "application/json";
    }

    if (MUTATING_METHODS.has(method)) {
      const csrf = readCsrfCookie() || this.cachedCsrfToken;
      if (csrf) {
        headers[CSRF_HEADER_NAME] = csrf;
      }
    }

    const res = await this.fetchImpl(`${this.baseUrl}${path}`, {
      method,
      credentials: "include",
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: options.signal,
    });

    if (res.status === 204) {
      return undefined as T;
    }

    const contentType = res.headers.get("content-type") ?? "";
    const isJson = contentType.includes("application/json");
    const payload = isJson ? await res.json().catch(() => null) : await res.text().catch(() => "");

    if (!res.ok) {
      const errMsg =
        payload && typeof payload === "object" && "error" in payload && typeof payload.error === "string"
          ? payload.error
          : typeof payload === "string" && payload.trim()
            ? payload.trim()
            : `Request failed with status ${res.status}`;
      throw new ApiError(res.status, errMsg);
    }

    if (payload && typeof payload === "object" && "csrf_token" in payload && typeof payload.csrf_token === "string") {
      this.cachedCsrfToken = payload.csrf_token;
    }

    return payload as T;
  }

  // --- Session & Auth ---

  async getMe(signal?: AbortSignal): Promise<SessionUser> {
    const res = await this.fetchImpl(`${this.baseUrl}/api/v1/me`, {
      method: "GET",
      credentials: "include",
      headers: { Accept: "application/json" },
      signal,
    });
    const data = (await res.json().catch(() => ({ authenticated: false }))) as SessionUser;
    if (data.csrf_token) {
      this.cachedCsrfToken = data.csrf_token;
    }
    return data;
  }

  loginWithPassword(input: { username: string; password: string }): Promise<LoginResponse> {
    return this.request<LoginResponse>("/api/v1/auth/login/password", {
      method: "POST",
      body: input,
    });
  }

  createPrincipal(input: {
    username: string;
    email: string;
    password: string;
  }): Promise<Principal> {
    return this.request<Principal>("/api/v1/auth/principals", {
      method: "POST",
      body: { ...input, email_verified: true },
    });
  }

  logout(): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>("/api/v1/auth/logout", {
      method: "POST",
      body: {},
    });
  }

  revokeSession(input?: { session_id?: string }): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>("/api/v1/auth/sessions/revoke", {
      method: "POST",
      body: input ?? {},
    });
  }

  beginPasskeyLogin(username?: string): Promise<PasskeyBeginResponse> {
    return this.request<PasskeyBeginResponse>("/api/v1/auth/passkeys/login/begin", {
      method: "POST",
      body: { username: username ?? "" },
    });
  }

  finishPasskeyLogin(payload: {
    challenge: string;
    credential_id: string;
    client_data_json: string;
    authenticator_data: string;
    signature: string;
  }): Promise<LoginResponse> {
    return this.request<LoginResponse>("/api/v1/auth/passkeys/login/finish", {
      method: "POST",
      body: payload,
    });
  }

  beginPasskeyRegistration(principalId: string): Promise<PasskeyBeginResponse> {
    return this.request<PasskeyBeginResponse>("/api/v1/auth/passkeys/register/begin", {
      method: "POST",
      body: { principal_id: principalId },
    });
  }

  finishPasskeyRegistration(payload: {
    challenge: string;
    client_data_json: string;
    attestation_object: string;
    name?: string;
  }): Promise<PasskeyCredential> {
    return this.request<PasskeyCredential>("/api/v1/auth/passkeys/register/finish", {
      method: "POST",
      body: payload,
    });
  }

  // --- Settings: SSH Keys, GPG Keys, PATs ---

  async listSshKeys(principalId: string): Promise<SSHPublicKey[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ keys: SSHPublicKey[] | null }>(
      `/api/v1/auth/ssh-keys?principal_id=${q}`,
    );
    return res.keys ?? [];
  }

  registerSshKey(input: {
    principal_id: string;
    title: string;
    public_key_material: string;
    signing_enabled: boolean;
  }): Promise<SSHPublicKey> {
    return this.request<SSHPublicKey>("/api/v1/auth/ssh-keys", {
      method: "POST",
      body: input,
    });
  }

  deleteSshKey(id: string): Promise<void> {
    return this.request<void>(`/api/v1/auth/ssh-keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  async listGpgKeys(principalId: string): Promise<GPGPublicKey[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ keys: GPGPublicKey[] | null }>(
      `/api/v1/auth/gpg-keys?principal_id=${q}`,
    );
    return res.keys ?? [];
  }

  registerGpgKey(input: {
    principal_id: string;
    armored_key: string;
  }): Promise<GPGPublicKey> {
    return this.request<GPGPublicKey>("/api/v1/auth/gpg-keys", {
      method: "POST",
      body: input,
    });
  }

  deleteGpgKey(id: string): Promise<void> {
    return this.request<void>(`/api/v1/auth/gpg-keys/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  async listPats(principalId: string): Promise<PersonalAccessToken[]> {
    const q = encodeURIComponent(principalId);
    const res = await this.request<{ tokens: PersonalAccessToken[] | null }>(
      `/api/v1/auth/pats?principal_id=${q}`,
    );
    return res.tokens ?? [];
  }

  createPat(input: {
    principal_id: string;
    name: string;
    scopes: string[];
    expires_at?: string;
  }): Promise<CreatePATResponse> {
    return this.request<CreatePATResponse>("/api/v1/auth/pats", {
      method: "POST",
      body: input,
    });
  }

  revokePat(id: string): Promise<{ revoked: boolean }> {
    return this.request<{ revoked: boolean }>(`/api/v1/auth/pats/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  }

  // --- Review: Pull Requests, Stack, Diffs, Comments, Reviews, Signatures ---

  async listPullRequests(repoId: string, state?: string): Promise<PullRequest[]> {
    const query = state && state !== "ALL" ? `?state=${encodeURIComponent(state)}` : "";
    const res = await this.request<{ pull_requests: PullRequest[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls${query}`,
    );
    return res.pull_requests ?? [];
  }

  getPullRequest(repoId: string, prId: string): Promise<PullRequestDetailResponse> {
    return this.request<PullRequestDetailResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}`,
    );
  }

  openPullRequest(
    repoId: string,
    input: {
      title: string;
      description: string;
      author_id: string;
      source_branch: string;
      target_branch: string;
      head_commit_oid?: string;
      base_commit_oid?: string;
      draft?: boolean;
      stack_merge_mode?: StackMergeMode;
    },
  ): Promise<PullRequest> {
    return this.request<PullRequest>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls`,
      { method: "POST", body: input },
    );
  }

  getPullRequestDiff(repoId: string, prId: string): Promise<BackendDiffResponse> {
    return this.request<BackendDiffResponse>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/diff`,
    );
  }

  async listReviews(repoId: string, prId: string): Promise<ReviewItem[]> {
    const res = await this.request<{ reviews: ReviewItem[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/reviews`,
    );
    return res.reviews ?? [];
  }

  submitReview(
    repoId: string,
    prId: string,
    input: { reviewer_id: string; decision: ReviewDecision; summary: string },
  ): Promise<ReviewItem> {
    return this.request<ReviewItem>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/reviews`,
      { method: "POST", body: input },
    );
  }

  async listComments(repoId: string, prId: string): Promise<InlineComment[]> {
    const res = await this.request<{ comments: InlineComment[] | null }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments`,
    );
    return res.comments ?? [];
  }

  createComment(
    repoId: string,
    prId: string,
    input: {
      thread_id?: string;
      author_id: string;
      file_path: string;
      line_number: number;
      commit_oid?: string;
      body: string;
    },
  ): Promise<InlineComment> {
    return this.request<InlineComment>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/comments`,
      { method: "POST", body: input },
    );
  }

  resolveThread(repoId: string, prId: string, threadId: string): Promise<{ resolved: boolean }> {
    return this.request<{ resolved: boolean }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/threads/${encodeURIComponent(threadId)}/resolve`,
      { method: "POST", body: {} },
    );
  }

  unresolveThread(repoId: string, prId: string, threadId: string): Promise<{ resolved: boolean }> {
    return this.request<{ resolved: boolean }>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/threads/${encodeURIComponent(threadId)}/unresolve`,
      { method: "POST", body: {} },
    );
  }

  mergePullRequest(
    repoId: string,
    prId: string,
    input: { merge_mode: StackMergeMode; actor_id: string },
  ): Promise<MergePRResult> {
    return this.request<MergePRResult>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/pulls/${encodeURIComponent(prId)}/merge`,
      { method: "POST", body: input },
    );
  }

  getCommitSignature(repoId: string, commitOid: string): Promise<CommitSignature> {
    return this.request<CommitSignature>(
      `/api/v1/review/repos/${encodeURIComponent(repoId)}/commits/${encodeURIComponent(commitOid)}/signature`,
    );
  }

  blobUrl(tenantId: string, repoId: string, blobOid: string): string {
    return `${this.baseUrl}/api/v1/repos/${encodeURIComponent(tenantId)}/${encodeURIComponent(repoId)}/blobs/${encodeURIComponent(blobOid)}`;
  }
}

export const apiClient = new StravinApiClient();
