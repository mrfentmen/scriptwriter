'use strict';
const { test } = require('node:test');
const assert = require('node:assert');
const { loadApp } = require('./helpers');

function fresh() {
  const { app, localStorage } = loadApp();
  return { app, localStorage };
}

test('createScript makes a blank script with default fields', () => {
  const { app } = fresh();
  const s = app.createScript(null);
  assert.ok(s.id);
  assert.strictEqual(s.title, 'Untitled Script');
  assert.strictEqual(s.content, '');
  assert.strictEqual(s.deletedAt, null);
  assert.strictEqual(typeof s.createdAt, 'number');
});

test('createScript applies a template title and content', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'My Film', content: 'FADE IN:' });
  assert.strictEqual(s.title, 'My Film');
  assert.strictEqual(s.content, 'FADE IN:');
});

test('upsertScript adds a new script and getScript finds it', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'A' });
  app.upsertScript(s);
  assert.strictEqual(app.getScript(s.id).title, 'A');
  assert.strictEqual(app.loadScripts().length, 1);
});

test('upsertScript updates an existing script without duplicating', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'A' });
  app.upsertScript(s);
  s.title = 'B';
  s.content = 'new text';
  app.upsertScript(s);
  assert.strictEqual(app.loadScripts().length, 1);
  assert.strictEqual(app.getScript(s.id).title, 'B');
  assert.strictEqual(app.getScript(s.id).content, 'new text');
});

test('deleteScript soft-deletes (deletedAt set) and keeps content', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'A', content: 'keep me' });
  app.upsertScript(s);
  app.deleteScript(s.id);
  const after = app.getScript(s.id);
  assert.ok(after.deletedAt, 'deletedAt should be set');
  assert.strictEqual(after.content, 'keep me');
});

test('restoreScript clears deletedAt', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'A' });
  app.upsertScript(s);
  app.deleteScript(s.id);
  app.restoreScript(s.id);
  assert.strictEqual(app.getScript(s.id).deletedAt, null);
});

test('purgeScript removes the script and its undo history', () => {
  const { app, localStorage } = fresh();
  const s = app.createScript({ title: 'A' });
  app.upsertScript(s);
  localStorage.setItem('sw:undo:' + s.id, JSON.stringify({ undo: [], redo: [] }));
  app.purgeScript(s.id);
  assert.strictEqual(app.getScript(s.id), null);
  assert.strictEqual(localStorage.getItem('sw:undo:' + s.id), null);
});

test('emptyTrash purges only deleted scripts', () => {
  const { app, localStorage } = fresh();
  const live = app.createScript({ title: 'live' });
  const dead = app.createScript({ title: 'dead' });
  app.upsertScript(live);
  app.upsertScript(dead);
  app.deleteScript(dead.id);
  localStorage.setItem('sw:undo:' + dead.id, 'x');
  app.emptyTrash();
  assert.strictEqual(app.loadScripts().length, 1);
  assert.strictEqual(app.getScript(live.id).title, 'live');
  assert.strictEqual(localStorage.getItem('sw:undo:' + dead.id), null);
});

test('duplicateScript copies content and metadata', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'Original', logline: 'A pitch', content: 'INT. X - DAY\n' });
  s.byline = 'Me';
  s.contact = 'me@x.com';
  s.wordGoal = 5000;
  app.upsertScript(s);
  const copy = app.duplicateScript(s.id);
  assert.ok(copy);
  assert.notStrictEqual(copy.id, s.id);
  assert.strictEqual(copy.title, 'Original (copy)');
  assert.strictEqual(copy.content, s.content);
  assert.strictEqual(copy.byline, 'Me');
  assert.strictEqual(copy.contact, 'me@x.com');
  assert.strictEqual(copy.wordGoal, 5000);
  assert.strictEqual(app.loadScripts().length, 2);
});

test('duplicateScript returns null for unknown id', () => {
  const { app } = fresh();
  assert.strictEqual(app.duplicateScript('nope'), null);
});

test('persistence round-trips through the localStorage shim', () => {
  const { app } = fresh();
  const s = app.createScript({ title: 'Persist', content: 'hello' });
  app.upsertScript(s);
  const raw = app.loadScripts();
  assert.strictEqual(JSON.parse(JSON.stringify(raw))[0].content, 'hello');
});
