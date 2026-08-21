// ScriptWriter — fully client-side app. All data lives in localStorage under
// one key (sw:scripts) so nothing ever needs a server or an account.

// ---- storage ---------------------------------------------------------------

var SCRIPTS_KEY = 'sw:scripts';

function loadScripts() {
  try {
    return JSON.parse(localStorage.getItem(SCRIPTS_KEY) || '[]');
  } catch (e) { return []; }
}

function saveScripts(list) {
  try { localStorage.setItem(SCRIPTS_KEY, JSON.stringify(list)); } catch (e) {}
}

function getScript(id) {
  return loadScripts().find(function (s) { return String(s.id) === String(id); }) || null;
}

function upsertScript(script) {
  var list = loadScripts();
  var idx = list.findIndex(function (s) { return String(s.id) === String(script.id); });
  if (idx >= 0) { list[idx] = script; } else { list.unshift(script); }
  saveScripts(list);
}

function newScriptId() {
  return Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
}

function createScript(template) {
  var now = Date.now();
  return {
    id: newScriptId(),
    title: (template && template.title) || 'Untitled Script',
    logline: (template && template.logline) || '',
    byline: '',
    contact: '',
    wordGoal: 0,
    content: (template && template.content) || '',
    createdAt: now,
    updatedAt: now,
    deletedAt: null
  };
}

function deleteScript(id) {
  var list = loadScripts();
  var s = list.find(function (x) { return String(x.id) === String(id); });
  if (s) { s.deletedAt = Date.now(); saveScripts(list); }
}

function restoreScript(id) {
  var list = loadScripts();
  var s = list.find(function (x) { return String(x.id) === String(id); });
  if (s) { s.deletedAt = null; saveScripts(list); }
}

function purgeScript(id) {
  saveScripts(loadScripts().filter(function (s) { return String(s.id) !== String(id); }));
  try { localStorage.removeItem('sw:undo:' + id); } catch (e) {}
}

function emptyTrash() {
  var purged = loadScripts().filter(function (s) { return s.deletedAt; });
  purged.forEach(function (s) { try { localStorage.removeItem('sw:undo:' + s.id); } catch (e) {} });
  saveScripts(loadScripts().filter(function (s) { return !s.deletedAt; }));
}

function duplicateScript(id) {
  var s = getScript(id);
  if (!s) return null;
  var copy = createScript({ title: s.title + ' (copy)', logline: s.logline, content: s.content });
  copy.byline = s.byline;
  copy.contact = s.contact;
  copy.wordGoal = s.wordGoal;
  upsertScript(copy);
  return copy;
}

// ---- screenplay formatting (ported from format.go) --------------------------

var headingRe = /^(INT\.?|EXT\.?|INT\.?\/EXT\.?|EST\.?)\s+.+/i;
var transitionRe = /^(fade\s*(in|out|to\s*black)?|cut\s*to|dissolve\s*to|smash\s*cut\s*to|match\s*cut\s*to|iris\s*(in|out))\s*:?\s*$/i;
var parenRe = /^\(.+\)\s*$/;

function isAllCaps(line) {
  if (!/[A-Z]/.test(line)) return false;
  for (var i = 0; i < line.length; i++) {
    var c = line[i];
    if (/[a-z]/.test(c)) return false;
    if (!/[A-Z0-9 \t.,'"\-?!:;()&]/.test(c)) return false;
  }
  return true;
}

function looksLikeCue(line, next) {
  if (!isAllCaps(line) || line.length < 2 || line.length > 40) return false;
  if (headingRe.test(line) || transitionRe.test(line)) return false;
  if (/^(THE|A) /i.test(line)) return false;
  var n = (next || '').trim();
  if (!n || n === '(') return false;
  if (isAllCaps(n) || headingRe.test(n)) return false;
  return true;
}

function blockEndsWithCue(out) {
  for (var i = out.length - 1; i >= 0; i--) {
    if (out[i] === '') return false;
    var t = out[i].trim();
    if (out[i].indexOf('          ') === 0) return true;   // char indent
    if (parenRe.test(t)) return true;
    if (out[i].indexOf('    ') === 0) continue;            // dialogue indent
    return false;
  }
  return false;
}

// formatForTxt renders raw text as a readable plain-text screenplay. It never
// drops a non-empty line (matches format.go).
function formatForTxt(raw) {
  var lines = String(raw || '').split('\n');
  var out = [];
  var prevBlank = true;
  function sep() {
    if (out.length && out[out.length - 1] !== '') out.push('');
  }
  for (var i = 0; i < lines.length; i++) {
    var line = lines[i].replace(/[ \t]+$/, '');
    var trimmed = line.trim();
    if (!trimmed) {
      if (!prevBlank) out.push('');
      prevBlank = true;
      continue;
    }
    var next = '';
    for (var j = i + 1; j < lines.length; j++) {
      if (lines[j].trim()) { next = lines[j].trim(); break; }
    }
    if (headingRe.test(trimmed)) { sep(); out.push(trimmed.toUpperCase()); }
    else if (transitionRe.test(trimmed)) { sep(); out.push(trimmed.toUpperCase()); }
    else if (parenRe.test(trimmed)) { out.push('      ' + trimmed); }
    else if (looksLikeCue(trimmed, next)) { sep(); out.push('          ' + trimmed); }
    else if (blockEndsWithCue(out)) { out.push('    ' + trimmed); }
    else { out.push(trimmed); }
    prevBlank = false;
  }
  if (blockEndsWithCue(out)) out.push('');
  while (out.length && out[out.length - 1] === '') out.pop();
  return out.join('\n') + '\n';
}

// ---- other exporters (ported from fdx.go / format.go) -----------------------

function xmlEscape(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&apos;');
}

function htmlEscape(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

// classifyLine returns the screenplay element kind for one trimmed line.
function classifyLine(trimmed, next) {
  if (headingRe.test(trimmed)) return 'heading';
  if (transitionRe.test(trimmed)) return 'transition';
  if (parenRe.test(trimmed)) return 'paren';
  if (looksLikeCue(trimmed, next)) return 'cue';
  return 'action';
}

function formatForFDX(script) {
  var b = [];
  b.push('<?xml version="1.0" encoding="UTF-8" standalone="no" ?>');
  b.push('<FinalDraft DocumentType="Script" Template="No" Version="1">');
  var title = (script.title || '').trim();
  if (title) {
    b.push('  <Title>');
    b.push('    <Content>');
    b.push('      <Paragraph Type="Title">');
    b.push('        <Text>' + xmlEscape(title) + '</Text>');
    b.push('      </Paragraph>');
    b.push('    </Content>');
    b.push('  </Title>');
  }
  var logline = (script.logline || '').trim();
  if (logline) {
    b.push('  <Notes>');
    b.push('    <Note>');
    b.push('      <Text>' + xmlEscape(logline) + '</Text>');
    b.push('    </Note>');
    b.push('  </Notes>');
  }
  b.push('  <Content>');
  var lines = String(script.content || '').split('\n');
  var inSpeech = false;
  for (var i = 0; i < lines.length; i++) {
    var trimmed = lines[i].trim();
    if (!trimmed) { inSpeech = false; continue; }
    var next = '';
    for (var j = i + 1; j < lines.length; j++) {
      if (lines[j].trim()) { next = lines[j].trim(); break; }
    }
    var kind = classifyLine(trimmed, next);
    var typ;
    if (kind === 'heading') typ = 1;
    else if (kind === 'transition') typ = 6;
    else if (kind === 'paren') typ = 5;
    else if (kind === 'cue') typ = 3;
    else typ = 2;
    if (typ === 3) inSpeech = true;
    else if (typ === 1 || typ === 6) inSpeech = false;
    else if (inSpeech && typ === 2) typ = 4;
    b.push('    <Paragraph Type="' + typ + '">');
    b.push('      <Text>' + xmlEscape(trimmed) + '</Text>');
    b.push('    </Paragraph>');
  }
  b.push('  </Content>');
  b.push('</FinalDraft>');
  return b.join('\n') + '\n';
}

function formatForHTML(script) {
  var title = (script.title || '').trim() || 'Untitled Script';
  var byline = (script.byline || '').trim();
  var contact = (script.contact || '').trim();
  var b = [];
  b.push('<!doctype html>');
  b.push('<html lang="en">');
  b.push('<head>');
  b.push('  <meta charset="UTF-8">');
  b.push('  <meta name="viewport" content="width=device-width, initial-scale=1.0">');
  b.push('  <title>' + htmlEscape(title) + '</title>');
  b.push('  <style>');
  b.push('    body {font-family: Courier, monospace; margin: 0; padding: 2rem; background: #fff; color: #000; line-height: 1.4;}');
  b.push('    .screenplay {max-width: 720px; margin: 0 auto;}');
  b.push('    .title {text-align: center; text-transform: uppercase; font-weight: bold; font-size: 1.3rem; margin-bottom: 0.25rem;}');
  b.push('    .byline, .contact {text-align: center; margin: 0.1rem 0;}');
  b.push('    .heading {text-transform: uppercase; font-weight: bold; margin: 1.2rem 0 0.5rem;}');
  b.push('    .transition {text-transform: uppercase; text-align: right; font-weight: bold; margin: 1rem 0;}');
  b.push('    .cue {text-transform: uppercase; text-align: center; font-weight: bold; margin: 1rem 0 0.1rem;}');
  b.push('    .dialogue {margin: 0.1rem 3.5rem;}');
  b.push('    .paren {margin: 0.1rem 3rem; font-style: italic;}');
  b.push('    .action {margin: 0.4rem 0;}');
  b.push('    .pagebreak {page-break-before: always;}');
  b.push('    @media print {body {padding: 0;}}');
  b.push('  </style>');
  b.push('</head>');
  b.push('<body>');
  b.push('  <div class="screenplay">');
  b.push('    <div class="title">' + htmlEscape(title) + '</div>');
  if (byline) b.push('    <div class="byline">' + htmlEscape(byline) + '</div>');
  if (contact) b.push('    <div class="contact">' + htmlEscape(contact) + '</div>');
  b.push('    <div class="content">');
  var lines = String(script.content || '').split('\n');
  var inSpeech = false;
  for (var i = 0; i < lines.length; i++) {
    var trimmed = lines[i].trim();
    if (!trimmed) { inSpeech = false; continue; }
    var next = '';
    for (var j = i + 1; j < lines.length; j++) {
      if (lines[j].trim()) { next = lines[j].trim(); break; }
    }
    var kind = classifyLine(trimmed, next);
    if (kind === 'cue') inSpeech = true;
    else if (kind === 'heading' || kind === 'transition') inSpeech = false;
    else if (inSpeech && kind === 'action') kind = 'dialogue';
    var cls = kind;
    var text = htmlEscape(kind === 'heading' || kind === 'transition' || kind === 'cue' ? trimmed.toUpperCase() : trimmed);
    b.push('      <p class="' + cls + '">' + text + '</p>');
  }
  b.push('    </div>');
  b.push('  </div>');
  b.push('</body>');
  b.push('</html>');
  return b.join('\n') + '\n';
}

// ---- misc helpers -----------------------------------------------------------

function slugify(title) {
  return String(title || 'untitled')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 60) || 'untitled';
}

function downloadBlob(text, name, mime) {
  var blob = new Blob([text], { type: mime || 'text/plain' });
  var url = URL.createObjectURL(blob);
  var a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  setTimeout(function () { URL.revokeObjectURL(url); }, 100);
}

function downloadJSON(obj, name) {
  downloadBlob(JSON.stringify(obj, null, 2), name, 'application/json');
}

// ---- zip backup (STORE method, no compression — fine for text) ------------

function crc32Table() {
  var t = [];
  for (var n = 0; n < 256; n++) {
    var c = n;
    for (var k = 0; k < 8; k++) c = (c & 1) ? (0xEDB88320 ^ (c >>> 1)) : (c >>> 1);
    t[n] = c >>> 0;
  }
  return t;
}

function crc32Bytes(bytes, table) {
  var crc = 0xFFFFFFFF;
  for (var i = 0; i < bytes.length; i++) crc = table[(crc ^ bytes[i]) & 0xFF] ^ (crc >>> 8);
  return (crc ^ 0xFFFFFFFF) >>> 0;
}

// buildZip(files) — files: [{ name, content }]. Returns a Uint8Array of a
// valid .zip using stored (uncompressed) entries, which is all text needs.
function buildZip(files) {
  var enc = new TextEncoder();
  var table = crc32Table();
  var d = new Date();
  var dosTime = ((d.getHours() << 11) | (d.getMinutes() << 5) | (d.getSeconds() >> 1)) & 0xFFFF;
  var dosDate = (((d.getFullYear() - 1980) << 9) | ((d.getMonth() + 1) << 5) | d.getDate()) & 0xFFFF;
  // All local file entries first, then the central directory, then EOCD.
  var locals = [];
  var central = [];
  var offset = 0;
  files.forEach(function (f) {
    var nameBytes = enc.encode(f.name);
    var dataBytes = enc.encode(f.content);
    var crc = crc32Bytes(dataBytes, table);
    var len = dataBytes.length;
    var local = new Uint8Array(30 + nameBytes.length + len);
    var lv = new DataView(local.buffer);
    lv.setUint32(0, 0x04034b50, true);
    lv.setUint16(4, 20, true);
    lv.setUint16(6, 0x0800, true);
    lv.setUint16(8, 0, true);
    lv.setUint16(10, dosTime, true);
    lv.setUint16(12, dosDate, true);
    lv.setUint32(14, crc, true);
    lv.setUint32(18, len, true);
    lv.setUint32(22, len, true);
    lv.setUint16(26, nameBytes.length, true);
    lv.setUint16(28, 0, true);
    local.set(nameBytes, 30);
    local.set(dataBytes, 30 + nameBytes.length);
    locals.push(local);
    central.push({ nameBytes: nameBytes, len: len, crc: crc, offset: offset, dosTime: dosTime, dosDate: dosDate });
    offset += local.length;
  });
  var centralStart = offset;
  var centralSize = 0;
  central.forEach(function (c) {
    var cen = new Uint8Array(46 + c.nameBytes.length);
    var cv = new DataView(cen.buffer);
    cv.setUint32(0, 0x02014b50, true);
    cv.setUint16(4, 20, true);
    cv.setUint16(6, 20, true);
    cv.setUint16(8, 0x0800, true);
    cv.setUint16(10, 0, true);
    cv.setUint16(12, c.dosTime, true);
    cv.setUint16(14, c.dosDate, true);
    cv.setUint32(16, c.crc, true);
    cv.setUint32(20, c.len, true);
    cv.setUint32(24, c.len, true);
    cv.setUint16(28, c.nameBytes.length, true);
    cv.setUint32(42, c.offset, true);
    cen.set(c.nameBytes, 46);
    locals.push(cen);
    centralSize += cen.length;
  });
  var eocd = new Uint8Array(22);
  var ev = new DataView(eocd.buffer);
  ev.setUint32(0, 0x06054b50, true);
  ev.setUint16(8, central.length, true);
  ev.setUint16(10, central.length, true);
  ev.setUint32(12, centralSize, true);
  ev.setUint32(16, centralStart, true);
  locals.push(eocd);
  var total = 0;
  locals.forEach(function (c) { total += c.length; });
  var out = new Uint8Array(total);
  var pos = 0;
  locals.forEach(function (c) { out.set(c, pos); pos += c.length; });
  return out;
}

function downloadZip(files, name) {
  var blob = new Blob([buildZip(files)], { type: 'application/zip' });
  var url = URL.createObjectURL(blob);
  var a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  setTimeout(function () { document.body.removeChild(a); URL.revokeObjectURL(url); }, 100);
}

function fmtDate(ms) {
  var d = new Date(ms);
  return d.toLocaleString();
}

function fmtDay(ms) {
  var d = new Date(ms);
  return d.toLocaleDateString();
}

// Starter templates for new scripts (ported from the Go server).
var scriptTemplates = {
  blank: { title: 'Untitled Script', desc: 'A completely empty page. Start from scratch.', content: '' },
  feature: { title: 'Feature Film', desc: 'A full 3-act feature: inciting incident, midpoint, climax. For stories 90–120 pages.', content: 'FADE IN:\n\nINT. LOCATION - DAY\n\n[Describe the world. Who is here? What are they doing?]\n\nPROTAGONIST\n[First line of dialogue goes here.]\n\n[Something happens that changes everything. This is the inciting incident.]\n\nINT. LOCATION - NIGHT\n\n[The protagonist tries to solve the problem. It does not go well.]\n\n[Midpoint: a big reveal or reversal that raises the stakes.]\n\nEXT. LOCATION - DAY\n\n[The darkest moment. It looks like the protagonist will fail.]\n\n[Climax: the protagonist faces the central conflict one last time.]\n\n[Resolution: how has the world changed?]\n\nFADE OUT.' },
  tv: { title: 'TV Pilot', desc: 'A one-hour series episode: cold open, three acts, a season hook.', content: 'FADE IN:\n\nCOLD OPEN\n\nINT. LOCATION - DAY\n\n[One scene that hooks the viewer before the title.]\n\nTITLE CARD\n\nACT ONE\n\nINT. LOCATION - NIGHT\n\n[Meet the protagonist in their ordinary world.]\n\n[The problem of the episode arrives. What do they want this week?]\n\nACT TWO\n\n[Complications. The plan makes things worse.]\n\n[Midpoint twist that changes the goal.]\n\nACT THREE\n\n[The confrontation. The protagonist acts on what they learned.]\n\n[Tag: a hint of the longer season arc.]\n\nFADE OUT.' },
  short: { title: 'Short Film', desc: 'One idea, one character, 1–15 pages. A moment, a problem, a payoff.', content: 'FADE IN:\n\nINT. LOCATION - DAY\n\n[A moment. One image or action that tells us who this person is.]\n\nCHARACTER\n[One line of dialogue.]\n\n[Something small goes wrong.]\n\n[The character makes a choice. It costs them something.]\n\n[The payoff — the story\'s single idea lands.]\n\nFADE OUT.' },
  stage: { title: 'Stage Play', desc: 'Theater format: acts and scenes, stage directions, curtain.', content: 'ACT I\n\nSCENE 1\n\n[A simple room. The sound of rain.]\n\nPROTAGONIST\n[First line.]\n\nSECOND CHARACTER\n[Reply.]\n\n(They look at each other. Neither speaks.)\n\n[The conflict of the play is introduced.]\n\nACT II\n\nSCENE 1\n\n[Complications multiply.]\n\nACT III\n\nSCENE 1\n\n[The confrontation and its aftermath.]\n\nCURTAIN.' },
  youtube: { title: 'YouTube Script', desc: 'Video structure: hook, intro, three main points, outro.', content: '[HOOK - first 15 seconds]\n[One sentence that makes someone stop scrolling.]\n\n[INTRO]\n[Who you are and what this video is about, in 30 seconds.]\n\n[MAIN POINT 1]\n[Say it. Show it. Example.]\n\n[MAIN POINT 2]\n[Say it. Show it. Example.]\n\n[MAIN POINT 3]\n[Say it. Show it. Example.]\n\n[OUTRO]\n[Recap the takeaway. Tell them what to watch next.]' }
};
