package main

import (
	"testing"

	"github.com/grodt-app/grodt/sdk"
)

// TestEveryManifestHandlerIsRegistered is the check sdk.Serve refuses to start the plugin with: every handler the
// manifest names is registered.
func TestEveryManifestHandlerIsRegistered(t *testing.T) {
	if err := sdk.Run(register, nil).CheckManifest("."); err != nil {
		t.Fatal(err)
	}
}
