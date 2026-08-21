// Shared test harness: loads public/app.js into a Node context with a
// localStorage shim and a minimal DOM stub, then exposes the app functions.
'use strict';

const fs = require('fs');
const path = require('path');
const vm = require('vm');

// In-memory localStorage so storage tests can run without a browser.
function makeLocalStorage() {
  const store = new Map();
  return {
    getItem: (k) => (store.has(String(k)) ? store.get(String(k)) : null),
    setItem: (k, v) => { store.set(String(k), String(v)); },
    removeItem: (k) => { store.delete(String(k)); },
    clear: () => { store.clear(); },
    _store: store,
  };
}

function loadApp() {
  const src = fs.readFileSync(path.join(__dirname, '..', 'public', 'app.js'), 'utf8');
  const localStorage = makeLocalStorage();

  // Minimal stubs for the few browser globals app.js touches at load time or
  // in download helpers (never exercised by the pure logic under test).
  const sandbox = {
    localStorage,
    document: { createElement: () => ({ click() {}, style: {}, setAttribute() {} }), body: { appendChild() {}, removeChild() {} } },
    URL: { createObjectURL: () => 'blob:test', revokeObjectURL: () => {} },
    Blob: class Blob {},
    TextEncoder,
    TextDecoder,
    console,
    Date,
    Math,
    JSON,
    String,
    Array,
    Object,
    RegExp,
    parseInt,
    isNaN,
  };
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  vm.runInContext(src, sandbox, { filename: 'app.js' });
  return { app: sandbox, localStorage };
}

module.exports = { loadApp };
