package config

import (
	"encoding/json"
	"fmt"

	_ "embed"
)

//go:embed example_providers.json
var exampleJSON []byte

// Example returns the API providers muster setup writes, generated from awesome-free-ai
// by internal/config/genexample. Secret values are never included; secrets are referenced by name.
func Example() File {
	var f File
	if err := json.Unmarshal(exampleJSON, &f); err != nil {
		panic(fmt.Sprintf("config: parsing embedded example_providers.json: %v", err))
	}
	return f
}
