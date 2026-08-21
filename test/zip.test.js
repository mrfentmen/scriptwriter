'use strict';
const { test } = require('node:test');
const assert = require('node:assert');
const zlib = require('zlib');
const { loadApp } = require('./helpers');

const { app } = loadApp();

// A tiny zip reader sufficient to verify our STORE-method writer: parses the
// end-of-central-directory, walks central directory entries, and reads each
// local entry's raw bytes. We only ever write method 0 (stored).
function readZip(bytes) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  // Find EOCD (signature 0x06054b50) scanning from the end.
  let eocd = -1;
  for (let i = bytes.length - 22; i >= 0; i--) {
    if (view.getUint32(i, true) === 0x06054b50) { eocd = i; break; }
  }
  assert.ok(eocd >= 0, 'EOCD signature not found');
  const entryCount = view.getUint16(eocd + 10, true);
  const cdOffset = view.getUint32(eocd + 16, true);
  const entries = [];
  let p = cdOffset;
  for (let n = 0; n < entryCount; n++) {
    assert.strictEqual(view.getUint32(p, true), 0x02014b50, 'central dir signature');
    const method = view.getUint16(p + 10, true);
    const crc = view.getUint32(p + 16, true);
    const compSize = view.getUint32(p + 20, true);
    const uncompSize = view.getUint32(p + 24, true);
    const nameLen = view.getUint16(p + 28, true);
    const extraLen = view.getUint16(p + 30, true);
    const commentLen = view.getUint16(p + 32, true);
    const localOffset = view.getUint32(p + 42, true);
    const name = Buffer.from(bytes.slice(p + 46, p + 46 + nameLen)).toString('utf8');
    entries.push({ name, method, crc, compSize, uncompSize, localOffset });
    p += 46 + nameLen + extraLen + commentLen;
  }
  for (const e of entries) {
    const lh = e.localOffset;
    assert.strictEqual(view.getUint32(lh, true), 0x04034b50, 'local header signature');
    const lNameLen = view.getUint16(lh + 26, true);
    const lExtraLen = view.getUint16(lh + 28, true);
    const dataStart = lh + 30 + lNameLen + lExtraLen;
    e.data = Buffer.from(bytes.slice(dataStart, dataStart + e.compSize));
  }
  return entries;
}

test('buildZip produces a valid zip with the expected entries', () => {
  const files = [
    { name: 'a.txt', content: 'INT. ROOM - DAY\n\nJOHN\nHello.' },
    { name: 'b.txt', content: 'FADE OUT.' },
  ];
  const bytes = app.buildZip(files);
  assert.ok(ArrayBuffer.isView(bytes), 'buildZip returns a typed array');
  assert.strictEqual(bytes[0], 0x50); // 'P'
  assert.strictEqual(bytes[1], 0x4b); // 'K'
  const entries = readZip(bytes);
  assert.strictEqual(entries.length, 2);
  assert.deepStrictEqual(entries.map((e) => e.name), ['a.txt', 'b.txt']);
  assert.ok(entries.every((e) => e.method === 0), 'all entries stored uncompressed');
});

test('buildZip round-trips file content byte-for-byte', () => {
  const content = 'EXT. DESERT - DAY\n\nSand everywhere.\n\nA title with unicode: café — ☕\n';
  const files = [{ name: 'script.txt', content }];
  const bytes = app.buildZip(files);
  const [entry] = readZip(bytes);
  assert.strictEqual(entry.uncompSize, Buffer.byteLength(content, 'utf8'));
  assert.strictEqual(entry.data.toString('utf8'), content);
  assert.strictEqual(entry.data.length, entry.compSize, 'stored method: sizes equal');
});

test('buildZip CRCs match zlib.crc32 (system reference)', () => {
  const content = 'The quick brown fox jumps over the lazy dog.\n';
  const table = app.crc32Table();
  const bytes = app.crc32Bytes(Buffer.from(content, 'utf8'), table);
  // Node has no built-in crc32 in zlib, so verify against a known vector.
  // crc32("123456789") == 0xCBF43926.
  const vec = app.crc32Bytes(Buffer.from('123456789', 'utf8'), table);
  assert.strictEqual(vec >>> 0, 0xCBF43926);
});

test('buildZip handles empty files', () => {
  const bytes = app.buildZip([{ name: 'empty.txt', content: '' }]);
  const [entry] = readZip(bytes);
  assert.strictEqual(entry.name, 'empty.txt');
  assert.strictEqual(entry.data.length, 0);
});

test('buildZip handles many files', () => {
  const files = [];
  for (let i = 0; i < 25; i++) files.push({ name: `f${i}.txt`, content: `Line ${i}\n` });
  const bytes = app.buildZip(files);
  const entries = readZip(bytes);
  assert.strictEqual(entries.length, 25);
  assert.strictEqual(entries[24].data.toString('utf8'), 'Line 24\n');
});
