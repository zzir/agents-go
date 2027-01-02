import { createClient } from '@hey-api/openapi-ts';
import { writeFile, mkdir, mkdtemp, readFile, readdir, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, relative } from 'node:path';

const output = 'src/generated/api';
const check = process.argv.includes('--check');
const tmp = await mkdtemp(join(tmpdir(), 'workbench-api-'));

async function files(root) {
  const all = await readdir(root, { recursive: true, withFileTypes: true });
  return all.filter(e => !e.isDirectory()).map(e => {
    if (!e.isFile()) throw new Error('Unexpected generated path ' + e.name);
    return relative(root, join(e.parentPath, e.name));
  }).sort();
}

try {
  const path = join(tmp, 'api');
  await createClient({
    input: '../../docs/swagger.yaml',
    output: { path },
    plugins: ['@hey-api/typescript', '@hey-api/sdk', '@hey-api/client-fetch'],
  });
  const fresh = await files(path);
  if (!fresh.includes('sdk.gen.ts')) throw new Error('Missing generated SDK');
  // Never give the generator a source directory to clean. Obsolete files need review.
  if (!check) await mkdir(output, { recursive: true });
  const existing = await files(output);
  const changes = [];
  for (const name of new Set([...fresh, ...existing])) {
    if (!fresh.includes(name)) changes.push('extra ' + name);
    else {
      const data = await readFile(join(path, name));
      const missing = !existing.includes(name);
      if (!missing && data.equals(await readFile(join(output, name)))) continue;
      if (check) changes.push((missing ? 'missing ' : 'changed ') + name);
      else {
        const destination = join(output, name);
        await mkdir(join(destination, '..'), { recursive: true });
        await writeFile(destination, data);
      }
    }
  }
  if (changes.length) throw new Error('Review ' + output + ' and run npm run gen:api\n' + changes.join('\n'));
} finally {
  await rm(tmp, { recursive: true, force: true });
}
