import assert from "node:assert/strict";
import { generateKeyPairSync, privateDecrypt, constants, createDecipheriv } from "node:crypto";
import test from "node:test";

import { base64ToBytes, bytesToBase64, sealLabel, sealValue, sealingAvailable } from "./seal.js";

// The controller's side: what kubeseal's HybridDecrypt does.
function open(privateKey, ciphertext, label) {
  const raw = Buffer.from(ciphertext, "base64");
  const n = raw.readUInt16BE(0);
  const session = privateDecrypt(
    { key: privateKey, oaepHash: "sha256", oaepLabel: Buffer.from(label), padding: constants.RSA_PKCS1_OAEP_PADDING },
    raw.subarray(2, 2 + n),
  );
  const body = raw.subarray(2 + n);
  const decipher = createDecipheriv("aes-256-gcm", session, Buffer.alloc(12));
  decipher.setAuthTag(body.subarray(body.length - 16));
  return Buffer.concat([decipher.update(body.subarray(0, body.length - 16)), decipher.final()]).toString("utf8");
}

test("sealLabel follows the controller's scopes", () => {
  assert.equal(sealLabel("strict", "shop", "db"), "shop/db");
  assert.equal(sealLabel("", "shop", "db"), "shop/db");
  assert.equal(sealLabel("namespace-wide", "shop", "db"), "shop");
  assert.equal(sealLabel("cluster-wide", "shop", "db"), "");
});

test("sealValue produces what the controller opens, bound to its label", async () => {
  const { publicKey, privateKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const spki = publicKey.export({ type: "spki", format: "der" }).toString("base64");
  for (const [scope, label] of [["strict", "shop/db"], ["namespace-wide", "shop"], ["cluster-wide", ""]]) {
    const value = "pässword with\nnewline and ünicode ✓ (" + scope + ")";
    const ct = await sealValue({ spki, label, plaintext: value });
    assert.equal(open(privateKey, ct, label), value);
    assert.ok(!ct.includes("pässword"));
    assert.throws(() => open(privateKey, ct, label + "x"));
    // RSA block length of the key sits in the first two bytes.
    assert.equal(base64ToBytes(ct).length > 2 + 256, true);
    assert.equal((base64ToBytes(ct)[0] << 8) | base64ToBytes(ct)[1], 256);
  }
});

test("sealValue refuses empty and oversized values and missing WebCrypto", async () => {
  const { publicKey } = generateKeyPairSync("rsa", { modulusLength: 2048 });
  const spki = publicKey.export({ type: "spki", format: "der" }).toString("base64");
  await assert.rejects(sealValue({ spki, label: "a/b", plaintext: "" }), /empty/);
  await assert.rejects(sealValue({ spki, label: "a/b", plaintext: "x".repeat(64 * 1024 + 1) }), /64 KiB/);
  await assert.rejects(sealValue({ spki, label: "a/b", plaintext: "x", cryptoImpl: {} }), /HTTPS/);
  assert.equal(sealingAvailable({}), false);
  assert.equal(sealingAvailable(), true);
});

test("base64 helpers round trip binary data", () => {
  const bytes = Uint8Array.from({ length: 70000 }, (_, i) => i % 256);
  assert.deepEqual(base64ToBytes(bytesToBase64(bytes)), bytes);
});
