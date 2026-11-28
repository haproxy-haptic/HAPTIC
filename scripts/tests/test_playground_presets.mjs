// Render every bundled playground preset through the built wasm engine, as the
// worker does, and fail on any load or render error.
// Usage: node scripts/tests/test_playground_presets.mjs <playground-bundle-dir>
import { readFile } from 'node:fs/promises';
import { createRequire } from 'node:module';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const bundle = path.resolve(process.argv[2] ?? '');
if (!process.argv[2]) {
  console.error('usage: test_playground_presets.mjs <playground-bundle-dir>');
  process.exit(2);
}
const read = (relative) => readFile(path.join(bundle, relative), 'utf8');

createRequire(import.meta.url)(path.join(bundle, 'wasm_exec.js'));
const go = new globalThis.Go();
const { instance } = await WebAssembly.instantiate(await readFile(path.join(bundle, 'playground.wasm')), go.importObject);
go.run(instance);

const load = (module) => import(pathToFileURL(path.join(bundle, module)).href);
const { PRESETS } = await load('presets.mjs');
const { createMigrationAssetLoader } = await load('migration-assets.mjs');
const migrationAssets = createMigrationAssetLoader(read);
const haproxyVersion = '3.4';
const failures = [];
for (const preset of PRESETS) {
  const [config, resources, schemas, coverage] = await Promise.all([
    read(preset.config), read(preset.resources), preset.schemas ? read(preset.schemas) : '',
    migrationAssets.coverageForPreset(preset.id)]);
  if (coverage.error) failures.push(`${preset.id}: migration coverage: ${coverage.error.message}`);
  const loadArgs = [config, schemas, haproxyVersion];
  if (typeof coverage.json === 'string') loadArgs.push(coverage.json);
  const loaded = globalThis.hapticLoadConfig(...loadArgs);
  const rendered = loaded?.error ? loaded : globalThis.hapticRender(resources);
  if (rendered?.error) {
    failures.push(`${preset.id}: ${rendered.error}`);
  } else if (!rendered?.haproxyCfg?.trim()) {
    failures.push(`${preset.id}: rendered an empty haproxy.cfg`);
  } else {
    console.log(`ok ${preset.id}`);
  }
}
if (failures.length) {
  console.error(`${failures.length}/${PRESETS.length} playground presets failed:\n${failures.join('\n')}`);
  process.exit(1);
}
process.exit(0);
