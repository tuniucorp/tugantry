import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("operation confirmation uses ordinary chat without frontend confirmation UI", async () => {
  const [page, css] = await Promise.all([
    readFile(new URL("./page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./globals.css", import.meta.url), "utf8"),
  ]);

  assert.doesNotMatch(page, /\/api\/v1\/integrations\/confirmations/u);
  assert.doesNotMatch(page, /\/api\/v1\/integrations\/dreamina\/confirmations/u);
  assert.doesNotMatch(page, /function ConfirmationMessage/u);
  assert.doesNotMatch(page, /confirmationSignature/u);
  assert.doesNotMatch(page, /className="confirmation-card"/u);
  assert.doesNotMatch(page, /className="confirmation-actions"/u);
  assert.doesNotMatch(page, /confirmation-backdrop/u);
  assert.doesNotMatch(page, /role="alertdialog"/u);
  assert.doesNotMatch(page, /trustedConfirmationContinuation/u);
  assert.doesNotMatch(css, /\.confirmation-card/u);
  assert.doesNotMatch(css, /\.confirmation-backdrop/u);
});
