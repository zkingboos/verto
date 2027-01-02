import assert from "node:assert/strict";
import test from "node:test";

import { formatBytes, formatK8sCPU, formatK8sMemory } from "./utils.js";

test("formatK8sMemory formats binary and decimal Kubernetes quantities", () => {
  assert.equal(formatK8sMemory("19380904Ki"), "18.5 GiB");
  assert.equal(formatK8sMemory("512Mi"), "512 MiB");
  assert.equal(formatK8sMemory("1024Mi"), "1 GiB");
  assert.equal(formatK8sMemory("4Gi"), "4 GiB");
  assert.equal(formatK8sMemory("2048Ki"), "2 MiB");
  assert.equal(formatK8sMemory("1Ti"), "1 TiB");
  assert.equal(formatK8sMemory("512"), "512 B");
  assert.equal(formatK8sMemory("1000000000"), "953.7 MiB");
  assert.equal(formatK8sMemory("1G"), "953.7 MiB");
  assert.equal(formatK8sMemory(""), "");
  assert.equal(formatK8sMemory("-"), "-");
  assert.equal(formatK8sMemory("unknown"), "unknown");
});

test("formatK8sCPU formats millicores, nanocores, and whole cores", () => {
  assert.equal(formatK8sCPU("2000m"), "2 vCPU");
  assert.equal(formatK8sCPU("500m"), "0.5 vCPU");
  assert.equal(formatK8sCPU("250m"), "0.25 vCPU");
  assert.equal(formatK8sCPU("1500m"), "1.5 vCPU");
  assert.equal(formatK8sCPU("100m"), "0.1 vCPU");
  assert.equal(formatK8sCPU("10m"), "0.01 vCPU");
  assert.equal(formatK8sCPU("4"), "4 vCPU");
  assert.equal(formatK8sCPU("1"), "1 vCPU");
  assert.equal(formatK8sCPU("500000000n"), "0.5 vCPU");
  assert.equal(formatK8sCPU(""), "");
  assert.equal(formatK8sCPU("-"), "-");
  assert.equal(formatK8sCPU("n/a"), "n/a");
});

test("formatBytes uses IEC units", () => {
  assert.equal(formatBytes(0), "0 B");
  assert.equal(formatBytes(512), "512 B");
  assert.equal(formatBytes(1536), "1.5 KiB");
  assert.equal(formatBytes(50 * 1024 * 1024), "50 MiB");
});
