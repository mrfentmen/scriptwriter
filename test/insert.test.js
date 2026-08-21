'use strict';
const { test } = require('node:test');
const assert = require('node:assert');
const { loadApp } = require('./helpers');

const { app } = loadApp();

test('inserting a scene heading on an empty page', () => {
  const r = app.computeInsert('', 0, 0, 'scene');
  assert.strictEqual(r.value, 'INT. LOCATION - DAY\n\n');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'LOCATION');
});

test('scene heading selects the LOCATION placeholder for typing over', () => {
  const r = app.computeInsert('', 0, 0, 'scene');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'LOCATION');
});

test('character insert selects CHARACTER NAME, all-caps', () => {
  const r = app.computeInsert('', 0, 0, 'character');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'CHARACTER NAME');
});

test('dialogue insert selects the placeholder', () => {
  const r = app.computeInsert('', 0, 0, 'dialogue');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'Dialogue line here.');
});

test('paren insert selects beat (without parens)', () => {
  const r = app.computeInsert('', 0, 0, 'paren');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'beat');
});

test('transition insert selects FADE OUT.', () => {
  const r = app.computeInsert('', 0, 0, 'transition');
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'FADE OUT.');
});

test('inserting into the middle of text adds spacing', () => {
  const r = app.computeInsert('Action line here.', 0, 0, 'scene');
  assert.ok(r.value.startsWith('INT. LOCATION - DAY\n\nAction line here.'));
});

test('selected text is reused as the placeholder', () => {
  const r = app.computeInsert('COFFEE SHOP', 0, 11, 'scene');
  // LOCATION is the fixed placeholder for scene, so selection is ignored there.
  assert.strictEqual(r.value.substring(r.selStart, r.selEnd), 'LOCATION');
});

test('selected text becomes the character name (uppercased)', () => {
  const r = app.computeInsert('john', 0, 4, 'character');
  // The placeholder was fully replaced by the selection, so nothing is left
  // to select — the caret sits right after the new name.
  assert.ok(r.value.includes('JOHN'));
  assert.strictEqual(r.selStart, r.selEnd);
  assert.ok(r.value.indexOf('JOHN') < r.selStart);
});

test('unknown kind returns null', () => {
  assert.strictEqual(app.computeInsert('', 0, 0, 'bogus'), null);
});

test('inserting after text on the same line separates with blank lines', () => {
  const r = app.computeInsert('FADE IN:', 8, 8, 'scene');
  assert.strictEqual(r.value, 'FADE IN:\n\nINT. LOCATION - DAY\n\n');
});

test('inserting at the start of a fresh line does not add leading blanks', () => {
  const r = app.computeInsert('INT. A - DAY\n', 14, 14, 'action');
  assert.ok(r.value.startsWith('INT. A - DAY\nDescribe the action here.\n\n'));
});

test('inserting a second scene after the first produces two blocks', () => {
  const first = app.computeInsert('', 0, 0, 'scene');
  const end = first.value.length;
  const second = app.computeInsert(first.value, end, end, 'scene');
  assert.strictEqual(second.value, 'INT. LOCATION - DAY\n\nINT. LOCATION - DAY\n\n');
});
