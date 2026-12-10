// Package engine runs the pod's sequence compiler, built as WebAssembly, on this computer: `benchpod seq check`
// compiles a sequence without a pod. It is the same C code the pod runs (benchpod-firmware, stm32h563/wasm,
// the file the Python SDK ships as sensor_def.wasm), so a program that compiles here compiles on the pod.
//
// The calling convention is the sensor engine's: the host copies each input into memory from sd_alloc, makes the
// call, reads the JSON the call wrote at out_ptr() (the call returns its length), then frees the inputs.
package engine

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

//go:embed sequence_engine.wasm
var wasmBytes []byte

// Engine is one instance of the compiler. Not safe for concurrent use.
type Engine struct {
	rt  wazero.Runtime
	mod api.Module
}

// New starts the compiler.
func New(ctx context.Context) (*Engine, error) {
	rt := wazero.NewRuntime(ctx)
	mod, err := rt.InstantiateWithConfig(ctx, wasmBytes, wazero.NewModuleConfig().WithName("seq"))
	if err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("sequence engine: %w", err)
	}
	for _, name := range []string{"sd_alloc", "sd_free", "out_ptr", "seq_compile"} {
		if mod.ExportedFunction(name) == nil {
			_ = rt.Close(ctx)
			return nil, fmt.Errorf("sequence engine: the embedded WASM has no export %q", name)
		}
	}
	return &Engine{rt: rt, mod: mod}, nil
}

// Close frees the instance.
func (e *Engine) Close(ctx context.Context) error { return e.rt.Close(ctx) }

func (e *Engine) call(ctx context.Context, name string, input []byte, extra ...uint64) (map[string]any, error) {
	alloc := e.mod.ExportedFunction("sd_alloc")
	res, err := alloc.Call(ctx, uint64(len(input)))
	if err != nil || res[0] == 0 {
		return nil, fmt.Errorf("sequence engine: out of memory")
	}
	ptr := uint32(res[0])
	defer func() { _, _ = e.mod.ExportedFunction("sd_free").Call(ctx, uint64(ptr)) }()
	if !e.mod.Memory().Write(ptr, input) {
		return nil, fmt.Errorf("sequence engine: cannot write the source")
	}
	argv := append([]uint64{uint64(ptr), uint64(len(input))}, extra...)
	out, err := e.mod.ExportedFunction(name).Call(ctx, argv...)
	if err != nil {
		return nil, fmt.Errorf("sequence engine: %s: %w", name, err)
	}
	n := uint32(out[0])
	p, err := e.mod.ExportedFunction("out_ptr").Call(ctx)
	if err != nil {
		return nil, fmt.Errorf("sequence engine: out_ptr: %w", err)
	}
	raw, ok := e.mod.Memory().Read(uint32(p[0]), n)
	if !ok {
		return nil, fmt.Errorf("sequence engine: cannot read the answer")
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("sequence engine: the answer is not JSON: %w", err)
	}
	return doc, nil
}

// Compile compiles source (already in the pod's words, see seq.Translate) with line numbers shifted by
// lineOffset. The answer is {"ok": true, "params": [...], "steps": n} or a compile error (ok false with line,
// col, message and fix).
func (e *Engine) Compile(ctx context.Context, source string, lineOffset int) (map[string]any, error) {
	return e.call(ctx, "seq_compile", []byte(source), uint64(uint32(int32(lineOffset))))
}
