// Wrap the exact GitHub Release binaries, with no install scripts or runtime downloads.
import { chmodSync, copyFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { execFileSync, spawnSync } from 'node:child_process';
import { resolve } from 'node:path';

const version = process.env.VERSION?.replace(/^v/, '');
if (!/^\d+\.\d+\.\d+(-[a-z0-9.-]+)?$/.test(version ?? '')) throw Error('Set VERSION');
const base = '@highcard-dev/druid-cli';
const destination = resolve('bin/npm');
const optionalDependencies = {};
function publish(id, fields, source, executable) {
  const dir = resolve(destination, id);
  mkdirSync(dir, {recursive: true});
  const name = id === 'cli' ? base : base + '-' + id;
  const manifest = {
    name, version, license: 'MIT', description: 'Druid CLI for Apps and Scrolls',
    repository: {type: 'git', url: 'git+https://github.com/highcard-dev/druid-cli.git'},
    files: [executable], ...fields,
  };
  writeFileSync(resolve(dir, 'package.json'), JSON.stringify(manifest, null, 2));
  copyFileSync('LICENSE', resolve(dir, 'LICENSE'));
  if (id === 'cli') copyFileSync('README.md', resolve(dir, 'README.md'));
  copyFileSync(source, resolve(dir, executable));
  chmodSync(resolve(dir, executable), 0o755);
  // A retry can resume after a partial release.
  if (spawnSync('npm', ['view', name + '@' + version, 'version']).status === 0) return;
  execFileSync('npm', ['publish', '--access', 'public', '--tag', process.env.NPM_TAG], {cwd: dir, stdio: 'inherit'});
}
for (const target of ['linux-amd64','linux-arm64','darwin-amd64','darwin-arm64','windows-amd64']) {
  const id = target.replace('windows','win32').replace('amd64','x64');
  const [os, cpu] = id.split('-');
  const ext = os === 'win32' ? '.exe' : '';
  publish(id, {os:[os],cpu:[cpu]}, 'bin/release/druid-' + target + ext, 'druid' + ext);
  optionalDependencies[base + '-' + id] = version;
}
publish('cli', {bin: {druid:'launch.cjs'}, optionalDependencies}, 'npm/launch.cjs', 'launch.cjs');
