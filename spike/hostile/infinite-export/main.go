//go:build wasip1

package main

func main() {}

//go:wasmexport hang
func hang() {
	for {
	}
}
