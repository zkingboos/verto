// Client-side mirror of the server's avatar validation (internal/web/avatar.go):
// non-empty, at most 512 KB, and a PNG/JPEG/WebP payload detected by magic
// bytes (http.DetectContentType), never by file name or the browser-reported
// MIME type. The server still enforces all of this.

export const MAX_AVATAR_BYTES = 512 * 1024;
export const AVATAR_ACCEPT = "image/png,image/jpeg,image/webp";

export const AVATAR_FORMAT_ERROR = "unsupported avatar image format (allowed: PNG, JPEG, WebP)";
export const AVATAR_SIZE_ERROR = `avatar image exceeds maximum size of ${MAX_AVATAR_BYTES / 1024} KB`;

function startsWith(bytes, sig, offset = 0) {
  return sig.every((b, i) => bytes[offset + i] === b);
}

// Mirrors Go's http.DetectContentType for the three allowed formats.
export function sniffImageType(bytes) {
  if (startsWith(bytes, [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])) return "image/png";
  if (startsWith(bytes, [0xff, 0xd8, 0xff])) return "image/jpeg";
  if (startsWith(bytes, [0x52, 0x49, 0x46, 0x46]) && startsWith(bytes, [0x57, 0x45, 0x42, 0x50, 0x56, 0x50], 8)) {
    return "image/webp";
  }
  return "";
}

// Returns an error message, or "" when the file is acceptable.
export async function validateAvatarFile(file) {
  if (!file || file.size === 0) return "avatar image is empty";
  if (file.size > MAX_AVATAR_BYTES) return AVATAR_SIZE_ERROR;
  const head = new Uint8Array(await file.slice(0, 16).arrayBuffer());
  if (!sniffImageType(head)) return AVATAR_FORMAT_ERROR;
  return "";
}
