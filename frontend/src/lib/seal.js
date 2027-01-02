// Seals a value for a Bitnami sealed-secrets controller in the browser, so the
// plaintext never leaves the page: Verto's server only ever receives the
// ciphertext. The format is kubeseal's:
//
//   base64( len(rsa)[2 bytes, big endian] || RSA-OAEP(SHA-256, label)(session key)
//           || AES-256-GCM(session key, zero nonce)(value) )
//
// The zero nonce is safe because the session key is random and used once. The
// label binds the ciphertext to where it may be unsealed (see sealLabel).

const encoder = new TextEncoder();

export const MAX_PLAINTEXT_BYTES = 64 * 1024;

// sealLabel is the RSA-OAEP label the controller requires for a scope:
// strict binds namespace/name, namespace-wide the namespace, cluster-wide
// nothing.
export function sealLabel(scope, namespace, name) {
  if (scope === "cluster-wide") return "";
  if (scope === "namespace-wide") return namespace;
  return namespace + "/" + name;
}

export function base64ToBytes(b64) {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function bytesToBase64(bytes) {
  let bin = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

// sealingAvailable reports whether WebCrypto can be used (browsers only
// expose it on HTTPS pages and on localhost).
export function sealingAvailable(c = globalThis.crypto) {
  return Boolean(c && c.subtle && typeof c.subtle.importKey === "function");
}

// sealValue returns the ciphertext of plaintext. spki is the controller's
// public key as base64 DER SubjectPublicKeyInfo (served by Verto from the
// controller's certificate).
export async function sealValue({ spki, label, plaintext, cryptoImpl = globalThis.crypto }) {
  if (!sealingAvailable(cryptoImpl)) {
    throw new Error("This browser cannot encrypt here: open Verto over HTTPS (or on localhost).");
  }
  const data = encoder.encode(plaintext);
  if (data.length === 0) throw new Error("The value is empty.");
  if (data.length > MAX_PLAINTEXT_BYTES) throw new Error("The value is larger than 64 KiB.");
  const { subtle } = cryptoImpl;
  const publicKey = await subtle.importKey(
    "spki",
    base64ToBytes(spki),
    { name: "RSA-OAEP", hash: "SHA-256" },
    false,
    ["encrypt"],
  );
  const session = cryptoImpl.getRandomValues(new Uint8Array(32));
  const wrapped = new Uint8Array(
    await subtle.encrypt({ name: "RSA-OAEP", label: encoder.encode(label) }, publicKey, session),
  );
  const aesKey = await subtle.importKey("raw", session, { name: "AES-GCM" }, false, ["encrypt"]);
  const sealed = new Uint8Array(
    await subtle.encrypt({ name: "AES-GCM", iv: new Uint8Array(12) }, aesKey, data),
  );
  session.fill(0);
  const out = new Uint8Array(2 + wrapped.length + sealed.length);
  out[0] = (wrapped.length >> 8) & 0xff;
  out[1] = wrapped.length & 0xff;
  out.set(wrapped, 2);
  out.set(sealed, 2 + wrapped.length);
  return bytesToBase64(out);
}
