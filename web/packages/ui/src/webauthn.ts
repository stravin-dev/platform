import type { LoginResponse, PasskeyCredential, StravinApiClient } from "./api";

export function base64UrlToUint8Array(value: string): Uint8Array<ArrayBuffer> {
  const normalized = value.replace(/-/g, "+").replace(/_/g, "/");
  const pad = normalized.length % 4 === 0 ? "" : "=".repeat(4 - (normalized.length % 4));
  const binary = atob(normalized + pad);
  const buffer = new ArrayBuffer(binary.length);
  const bytes = new Uint8Array(buffer);
  for (let i = 0; i < binary.length; i += 1) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

export function uint8ArrayToBase64Url(buffer: ArrayBuffer | Uint8Array): string {
  const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer);
  let binary = "";
  for (let i = 0; i < bytes.length; i += 1) {
    binary += String.fromCharCode(bytes[i] ?? 0);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

export function isWebAuthnSupported(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof navigator !== "undefined" &&
    "credentials" in navigator &&
    typeof PublicKeyCredential !== "undefined"
  );
}

/**
 * Authenticates via native WebAuthn navigator.credentials.get(), always using
 * the server-provided rp_id rather than deriving it from window.location.hostname.
 */
export async function runPasskeyLogin(
  client: StravinApiClient,
  username?: string,
): Promise<LoginResponse> {
  if (!isWebAuthnSupported()) {
    throw new Error("Passkeys (WebAuthn) require a secure browser context (HTTPS or localhost).");
  }

  const begin = await client.beginPasskeyLogin(username);
  const allowCredentials: PublicKeyCredentialDescriptor[] | undefined =
    begin.allow_credential_ids?.map((id) => ({
      type: "public-key",
      id: base64UrlToUint8Array(id),
    }));

  const credential = (await navigator.credentials.get({
    publicKey: {
      challenge: base64UrlToUint8Array(begin.challenge),
      rpId: begin.rp_id,
      allowCredentials,
      userVerification: "preferred",
    },
  })) as PublicKeyCredential | null;

  if (!credential) {
    throw new Error("Passkey authentication was cancelled.");
  }

  const response = credential.response as AuthenticatorAssertionResponse;
  return client.finishPasskeyLogin({
    challenge: begin.challenge,
    credential_id: uint8ArrayToBase64Url(credential.rawId),
    client_data_json: uint8ArrayToBase64Url(response.clientDataJSON),
    authenticator_data: uint8ArrayToBase64Url(response.authenticatorData),
    signature: uint8ArrayToBase64Url(response.signature),
  });
}

/**
 * Registers a new Passkey credential via native WebAuthn navigator.credentials.create().
 */
export async function runPasskeyRegistration(
  client: StravinApiClient,
  input: { principalId: string; username: string; displayName?: string; name?: string },
): Promise<PasskeyCredential> {
  if (!isWebAuthnSupported()) {
    throw new Error("Passkeys (WebAuthn) require a secure browser context (HTTPS or localhost).");
  }

  const begin = await client.beginPasskeyRegistration(input.principalId);
  const encoder = new TextEncoder();
  const userIdBytes = encoder.encode(input.principalId);

  const credential = (await navigator.credentials.create({
    publicKey: {
      challenge: base64UrlToUint8Array(begin.challenge),
      rp: {
        id: begin.rp_id,
        name: "Stravin",
      },
      user: {
        id: userIdBytes,
        name: input.username,
        displayName: input.displayName ?? input.username,
      },
      pubKeyCredParams: [
        { type: "public-key", alg: -7 }, // ES256
        { type: "public-key", alg: -8 }, // EdDSA
        { type: "public-key", alg: -257 }, // RS256
      ],
      authenticatorSelection: {
        residentKey: "preferred",
        userVerification: "preferred",
      },
      attestation: "none",
    },
  })) as PublicKeyCredential | null;

  if (!credential) {
    throw new Error("Passkey registration was cancelled.");
  }

  const response = credential.response as AuthenticatorAttestationResponse;
  return client.finishPasskeyRegistration({
    challenge: begin.challenge,
    client_data_json: uint8ArrayToBase64Url(response.clientDataJSON),
    attestation_object: uint8ArrayToBase64Url(response.attestationObject),
    name: input.name?.trim() || "Security Key / Passkey",
  });
}
