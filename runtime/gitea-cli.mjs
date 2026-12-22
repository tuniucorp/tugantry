#!/usr/bin/env node
// Compatibility command; scm is the canonical interface.
if (!process.env.TUGANTRY_SCM_BROKER_URL && process.env.TUGANTRY_GITEA_BROKER_URL) process.env.TUGANTRY_SCM_BROKER_URL = process.env.TUGANTRY_GITEA_BROKER_URL;
await import("./scm-cli.mjs");
