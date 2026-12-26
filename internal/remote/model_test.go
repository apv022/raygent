package remote

import (
	"context"
	"encoding/json"
	"net"
	"testing"
)

// A paired runner that predates the protocol fields must not receive a key
// for a setup it cannot honor, even if it recognizes runner-model-v1.
func TestOldRunnerDoesNotReceiveProtocolCredential(t *testing.T) {
	for _, tc := range []struct {
		ready receipt
		in    ModelSetup
	}{
		{receipt{}, ModelSetup{API: "responses"}},
		{receipt{Protocol: true}, ModelSetup{Provider: "anthropic", BaseURL: "https://proxy.example"}},
		{receipt{Protocol: true}, ModelSetup{BaseURL: "https://generativelanguage.googleapis.com"}},
	} {
		tc.ready.Device, tc.in.Device, tc.in.Key = "host", "host", "synthetic"
		sentToOld(t, tc.ready, tc.in)
	}
}

func sentToOld(t *testing.T, ready receipt, in ModelSetup) {
	client, host := net.Pipe()
	received := make(chan bool, 1)
	go func() {
		defer host.Close()
		dec := json.NewDecoder(host)
		var hello request
		if dec.Decode(&hello) != nil || hello.M != ModelCapability || hello.Device != "host" || writeLine(host, ready) != nil {
			received <- true
			return
		}
		var model ModelSetup
		received <- dec.Decode(&model) == nil
	}()
	saved := SendModel(t.Context(), func(context.Context) (net.Conn, error) { return client, nil }, in)
	if <-received || saved {
		t.Fatal("sent model credentials to an older runner")
	}
}
