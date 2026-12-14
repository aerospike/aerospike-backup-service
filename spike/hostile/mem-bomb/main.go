// Hostile wasm module for safety-limit testing: grows linear memory until the host limit is hit.
package main

func main() {
	var chunks [][]byte
	for {
		chunks = append(chunks, make([]byte, 1024*1024))
	}
}
