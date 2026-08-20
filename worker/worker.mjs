// ScriptWriter Cloudflare Worker entrypoint.
//
// Why this file exists: the Go app runs on Cloudflare Workers as WASM. The
// free plan enforces a 3 MiB script limit and a 10 ms per-request CPU limit,
// so the app is compiled with TinyGo (small, fast-booting wasm) and hosted
// inside a *Durable Object*, which gets 30 s of CPU per request: the Go
// runtime boots once per DO instance and every request is dispatched into the
// already-running runtime via binding.handleRequest().
//
// The wasm is imported as a module (`import mod from "./app.wasm"`) because
// Cloudflare only accepts pre-compiled wasm — runtime WebAssembly.compile()
// from bytes is disallowed ("Wasm code generation disallowed by embedder").
//
// Routing: the default fetch handler forwards every request to the single
// "global" ScriptWriter DO instance; the DO serves them all from Go.

import "./wasm_exec.js";
import mod from "./app.wasm";

// jsutil.TryCatch on the Go side calls globalThis.tryCatch; the generated
// worker.mjs defines it and our custom entrypoint must too.
globalThis.tryCatch = (fn) => {
  try {
    return {
      result: fn(),
    };
  } catch (e) {
    return {
      error: e,
    };
  }
};

// boot instantiates the pre-compiled wasm module and starts the Go program.
// go.run() never resolves (the Go server runs forever), so we only await the
// ready signal — after that, handleRequest dispatches into the live runtime.
async function boot(env) {
  const go = new Go();
  const binding = {};
  let markReady;
  const readyPromise = new Promise((resolve) => {
    markReady = resolve;
  });

  const instance = new WebAssembly.Instance(mod, {
    ...go.importObject,
    workers: {
      ready: () => markReady(),
    },
  });

  // The runtime context Go reads env/binding from (see jsutil.RuntimeContext
  // and cloudflare.Getenv). The DO's env carries the D1 binding + all vars.
  const runtimeCtx = { env, ctx: {}, binding };
  go.run(instance, runtimeCtx); // do not await — runs forever
  await readyPromise;
  return binding;
}

let bootPromise = null;
let bootedBinding = null;

// ScriptWriter is the Durable Object that hosts the Go runtime. Boots once per
// DO instance; every request after that dispatches into the running program.
export class ScriptWriter {
  constructor(state, env) {
    this.state = state;
    this.env = env;
  }

  async fetch(request) {
    if (!bootedBinding) {
      bootPromise = bootPromise || boot(this.env);
      bootedBinding = await bootPromise;
    }
    return bootedBinding.handleRequest(request);
  }
}

// Front worker: forward everything to the single global DO instance.
export default {
  async fetch(request, env, ctx) {
    const id = env.SCRIPTWRITER.idFromName("global");
    const stub = env.SCRIPTWRITER.get(id);
    return stub.fetch(request);
  },
};
