package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const reactorMemoryPages = 4096 // 256 MiB — Go wasm heap + YAML parse needs more than 32 MiB

// reactor holds a long-lived WASI reactor instance. Instantiate once, call validate many times.
type reactor struct {
	mod api.Module
}

func instantiateReactor(ctx context.Context, rt wazero.Runtime, compiled wazero.CompiledModule) (*reactor, error) {
	mc := wazero.NewModuleConfig().
		WithStartFunctions("_initialize").
		WithName("validator").
		WithStdout(io.Discard).
		WithStderr(io.Discard)
	mod, err := rt.InstantiateModule(ctx, compiled, mc)
	if err != nil {
		return nil, fmt.Errorf("instantiate reactor: %w", err)
	}
	for _, name := range []string{"alloc", "free", "scratch_ptr", "scratch_cap", "copy_in", "validate", "result_ptr", "result_len"} {
		if mod.ExportedFunction(name) == nil {
			mod.Close(ctx)
			return nil, fmt.Errorf("missing export %q (not a reactor binary?)", name)
		}
	}
	return &reactor{mod: mod}, nil
}

func (r *reactor) Close(ctx context.Context) error {
	if r.mod == nil {
		return nil
	}
	return r.mod.Close(ctx)
}

func (r *reactor) Validate(parent context.Context, reqJSON []byte, timeout time.Duration) (response, error) {
	callCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	mem := r.mod.Memory()
	if mem == nil {
		return response{}, fmt.Errorf("module has no memory")
	}

	alloc := r.mod.ExportedFunction("alloc")
	free := r.mod.ExportedFunction("free")
	scratchPtrFn := r.mod.ExportedFunction("scratch_ptr")
	scratchCapFn := r.mod.ExportedFunction("scratch_cap")
	copyIn := r.mod.ExportedFunction("copy_in")
	validateFn := r.mod.ExportedFunction("validate")
	resultPtrFn := r.mod.ExportedFunction("result_ptr")
	resultLenFn := r.mod.ExportedFunction("result_len")

	inLen := uint64(len(reqJSON))
	if inLen == 0 {
		return response{}, fmt.Errorf("empty request")
	}

	capRets, err := scratchCapFn.Call(callCtx)
	if err != nil {
		return response{}, fmt.Errorf("scratch_cap: %w", err)
	}
	if inLen > capRets[0] {
		return response{}, fmt.Errorf("request %d exceeds scratch cap %d", inLen, capRets[0])
	}

	ptrRets, err := scratchPtrFn.Call(callCtx)
	if err != nil {
		return response{}, fmt.Errorf("scratch_ptr: %w", err)
	}
	scratchPtr := uint32(ptrRets[0])
	if !mem.Write(scratchPtr, reqJSON) {
		return response{}, fmt.Errorf("write scratch at ptr=%d len=%d failed", scratchPtr, inLen)
	}

	rets, err := alloc.Call(callCtx, inLen)
	if err != nil {
		return response{}, fmt.Errorf("alloc: %w", err)
	}
	inPtr := uint32(rets[0])
	defer func() {
		_, _ = free.Call(callCtx, uint64(inPtr))
	}()

	if _, err := copyIn.Call(callCtx, uint64(inPtr), inLen); err != nil {
		return response{}, fmt.Errorf("copy_in: %w", err)
	}

	if _, err := validateFn.Call(callCtx, uint64(inPtr), inLen); err != nil {
		return response{}, fmt.Errorf("validate: %w", err)
	}

	outPtrRets, err := resultPtrFn.Call(callCtx)
	if err != nil {
		return response{}, fmt.Errorf("result_ptr: %w", err)
	}
	lenRets, err := resultLenFn.Call(callCtx)
	if err != nil {
		return response{}, fmt.Errorf("result_len: %w", err)
	}
	outPtr := uint32(outPtrRets[0])
	outLen := uint32(lenRets[0])
	if outLen == 0 {
		return response{}, fmt.Errorf("empty result")
	}

	out, ok := mem.Read(outPtr, outLen)
	if !ok {
		return response{}, fmt.Errorf("read output at ptr=%d len=%d failed", outPtr, outLen)
	}

	var resp response
	if err := json.Unmarshal(out, &resp); err != nil {
		return response{}, fmt.Errorf("decode wasm: %w stdout=%s", err, string(out))
	}
	return resp, nil
}
