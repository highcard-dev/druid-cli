#!/usr/bin/env node
const { spawnSync } = require('node:child_process');
const target = process.platform + '-' + process.arch;
const name = '@highcard-dev/druid-cli-' + target;
let binary;
try {
  binary = require.resolve(name + (process.platform === 'win32' ? '/druid.exe' : '/druid'));
} catch {
  console.error('Missing ' + name + '. Install with optional dependencies enabled or use a native release.');
  process.exit(1);
}
const result = spawnSync(binary, process.argv.slice(2), { stdio: 'inherit' });
if (result.error) throw result.error;
if (result.signal) process.kill(process.pid, result.signal);
else process.exitCode = result.status;
