//go:build !wasip1

package main

import (
	"io"
	"os"
)

func main() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Stdout.Write(validateRequestJSON([]byte(`{"abi":1,"kind":"full-config","documents":{}}`)))
		os.Exit(1)
	}
	os.Stdout.Write(validateRequestJSON(data))
}
