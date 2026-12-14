//go:build wasip1

package main

import "unsafe"

// WASI reactor: GOOS=wasip1 GOARCH=wasm -buildmode=c-shared.
// Host calls _initialize once, then alloc / copy_in / validate / result_* on one instance.
// Input is copied by an exported function so the host never writes Go heap via Memory.Write.

var (
	pinned  = map[uint32][]byte{}
	outBuf  []byte
	scratch []byte
)

func main() {}

//go:wasmexport alloc
func alloc(n uint32) uint32 {
	if n == 0 {
		n = 1
	}
	b := make([]byte, n)
	p := uint32(uintptr(unsafe.Pointer(&b[0])))
	pinned[p] = b
	return p
}

//go:wasmexport free
func free(p uint32) {
	delete(pinned, p)
}

//go:wasmexport scratch_ptr
func scratchPtr() uint32 {
	if cap(scratch) < 1<<20 {
		scratch = make([]byte, 1<<20)
	}
	return uint32(uintptr(unsafe.Pointer(&scratch[0])))
}

//go:wasmexport scratch_cap
func scratchCap() uint32 {
	if cap(scratch) < 1<<20 {
		scratch = make([]byte, 1<<20)
	}
	return uint32(cap(scratch))
}

//go:wasmexport copy_in
func copyIn(dst uint32, n uint32) {
	buf := pinned[dst]
	if n > uint32(len(buf)) {
		n = uint32(len(buf))
	}
	if n > uint32(len(scratch)) {
		n = uint32(len(scratch))
	}
	copy(buf[:n], scratch[:n])
}

//go:wasmexport validate
func validate(inPtr, inLen uint32) uint32 {
	in := pinned[inPtr]
	if uint32(len(in)) < inLen {
		inLen = uint32(len(in))
	}
	outBuf = validateRequestJSON(in[:inLen])
	return uint32(len(outBuf))
}

//go:wasmexport result_ptr
func resultPtr() uint32 {
	if len(outBuf) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(&outBuf[0])))
}

//go:wasmexport result_len
func resultLen() uint32 {
	return uint32(len(outBuf))
}
