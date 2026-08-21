'use strict';
const { test } = require('node:test');
const assert = require('node:assert');
const { loadApp } = require('./helpers');

const { app } = loadApp();

test('formatForTxt is byte-lossless: every non-empty input line survives', () => {
  const raw = [
    'FADE IN:',
    '',
    'INT. COFFEE SHOP - DAY',
    '',
    'A quiet corner table. Morning light through the window.',
    '',
    'JULIA (20s)',
    'Lattes have gotten expensive.',
    '',
    'This line has  unusual   spacing and 1 number 42.',
    'ALLCAPS LINE THAT IS NOT A CUE',
    '(whispering)',
    'FADE OUT.',
  ].join('\n');

  const out = app.formatForTxt(raw);
  const outLines = out.split('\n');
  const nonEmptyOut = outLines.filter((l) => l.trim() !== '');
  const inputNonEmpty = raw.split('\n').filter((l) => l.trim() !== '');
  assert.strictEqual(nonEmptyOut.length, inputNonEmpty.length,
    'every non-empty input line must produce exactly one output line');
  // Every input line's trimmed text must appear in the output.
  for (const line of inputNonEmpty) {
    assert.ok(out.includes(line.trim()), `input line missing from output: "${line.trim()}"`);
  }
});

test('formatForTxt formats scene headings uppercase and unindented', () => {
  const out = app.formatForTxt('INT. HOUSE - DAY\n');
  assert.ok(out.includes('INT. HOUSE - DAY'));
  const line = out.split('\n').find((l) => l.includes('HOUSE'));
  assert.strictEqual(line, 'INT. HOUSE - DAY');
});

test('formatForTxt indents character cues and dialogue', () => {
  const out = app.formatForTxt('JOHN\nHello there.\n');
  const cue = out.split('\n').find((l) => l.includes('JOHN'));
  const dialogue = out.split('\n').find((l) => l.includes('Hello'));
  assert.ok(cue.startsWith('          '), 'character cue should be indented');
  assert.ok(dialogue.startsWith('    '), 'dialogue should be indented under the cue');
});

test('formatForTxt indents parentheticals', () => {
  const out = app.formatForTxt('(beat)\n');
  const line = out.split('\n').find((l) => l.includes('beat'));
  assert.ok(line.startsWith('      '), 'parenthetical should be indented');
});

test('formatForTxt handles empty input', () => {
  assert.strictEqual(app.formatForTxt(''), '\n');
  assert.strictEqual(app.formatForTxt(null), '\n');
  assert.strictEqual(app.formatForTxt(undefined), '\n');
});

test('formatForTxt collapses repeated blank lines but never drops text', () => {
  const raw = 'INT. A - DAY\n\n\n\n\nEXT. B - NIGHT\n';
  const out = app.formatForTxt(raw);
  assert.ok(out.includes('INT. A - DAY'));
  assert.ok(out.includes('EXT. B - NIGHT'));
});

test('classifyLine identifies each screenplay element', () => {
  assert.strictEqual(app.classifyLine('INT. HOUSE - DAY', ''), 'heading');
  assert.strictEqual(app.classifyLine('EXT. STREET - NIGHT', ''), 'heading');
  assert.strictEqual(app.classifyLine('FADE OUT.', ''), 'transition');
  assert.strictEqual(app.classifyLine('CUT TO:', ''), 'transition');
  assert.strictEqual(app.classifyLine('(beat)', ''), 'paren');
  assert.strictEqual(app.classifyLine('JOHN', 'Hello there.'), 'cue');
  assert.strictEqual(app.classifyLine('A quiet description.', 'JOHN'), 'action');
});

test('formatForFDX produces valid XML with type codes', () => {
  const script = { title: 'My Film', content: 'INT. ROOM - DAY\n\nJOHN\nHi.\n' };
  const out = app.formatForFDX(script);
  assert.ok(out.startsWith('<?xml'));
  assert.ok(out.includes('<Title>'));
  assert.ok(out.includes('My Film'));
  assert.ok(out.includes('Paragraph Type="1"'), 'heading type 1');
  assert.ok(out.includes('Paragraph Type="3"'), 'character cue type 3');
  assert.ok(out.includes('Paragraph Type="4"'), 'dialogue type 4');
  // Well-formedness: same number of open/close Content tags.
  assert.strictEqual((out.match(/<Content>/g) || []).length, (out.match(/<\/Content>/g) || []).length);
});

test('formatForFDX escapes XML special characters', () => {
  const script = { title: 'A&B <Film>', content: 'Dialogue with "quotes" and <tags>.\n' };
  const out = app.formatForFDX(script);
  assert.ok(out.includes('A&amp;B &lt;Film&gt;'));
  assert.ok(!out.includes('<Film>'), 'raw <Film> must be escaped');
});

test('formatForHTML produces a full page with title and content', () => {
  const script = { title: 'Test <Title>', byline: 'Someone', content: 'INT. ROOM - DAY\n' };
  const out = app.formatForHTML(script);
  assert.ok(out.includes('<!doctype html>'));
  assert.ok(out.includes('Test &lt;Title&gt;'));
  assert.ok(out.includes('class="byline"'));
  assert.ok(out.includes('class="heading"'));
});

test('formatForHTML escapes user text', () => {
  const script = { title: 'X', content: '<script>alert(1)</script>\n' };
  const out = app.formatForHTML(script);
  assert.ok(!out.includes('<script>alert(1)</script>'));
  assert.ok(out.includes('&lt;script&gt;'));
});
