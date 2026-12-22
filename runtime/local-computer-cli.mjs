#!/usr/bin/env node

const argv = process.argv.slice(2);

if (argv[0] === "--version" || argv[0] === "version") {
  process.stdout.write("local-computer version 3.3.0 (TuGantry controlled local capabilities)\n");
  process.exit(0);
}

if (argv.length === 0 || argv[0] === "--help" || argv[0] === "help") {
  process.stdout.write("Usage: local-computer browser <command> [arguments] | files list|import|export|remove ...\n");
  process.stdout.write("Capabilities: browser (Chrome for Testing), files (explicit Connector exchange transfers)\n");
  process.exit(0);
}

if (argv[0] === "files") {
  process.argv = [process.argv[0], process.argv[1], ...argv.slice(1)];
  await import("./local-computer-files-cli.mjs");
} else if (argv[0] !== "browser") {
  process.stderr.write(`unsupported local-computer capability: ${argv[0]}\n`);
  process.exit(2);
}

process.argv = [process.argv[0], process.argv[1], ...argv.slice(1)];
if (argv[0] === "browser") await import("./local-browser-cli.mjs");
