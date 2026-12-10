import {copyFile, mkdir} from 'node:fs/promises';
import {dirname, resolve} from 'node:path';
import {fileURLToPath} from 'node:url';

const siteRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const repoRoot = resolve(siteRoot, '..');
const output = resolve(siteRoot, 'build');
await mkdir(output, {recursive: true});

for (const name of ['llms.txt', 'llms-full.txt']) {
  await copyFile(resolve(repoRoot, name), resolve(output, name));
}
