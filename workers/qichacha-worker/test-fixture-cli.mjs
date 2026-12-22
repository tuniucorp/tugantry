#!/usr/bin/env node
import { readFileSync } from "node:fs";

const config = JSON.parse(readFileSync(`${process.env.HOME}/.qcc/config.json`, "utf8"));
process.stdout.write(JSON.stringify({ argv: process.argv.slice(2), authorization: config.mcp.authorization }) + "\n");
