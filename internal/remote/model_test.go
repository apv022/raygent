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
	client, host := net.Pipe()
	received := make(chan bool, 1)
	go func() {
		defer host.Close()
		dec := json.NewDecoder(host)
		var hello request
		if dec.Decode(&hello) != nil || hello.M != ModelCapability || hello.Device != "host" || writeLine(host, receipt{Device: "host"}) != nil {
			received <- true
			return
		}
		var model ModelSetup
		received <- dec.Decode(&model) == nil
	}()
	saved := SendModel(t.Context(), func(context.Context) (net.Conn, error) { return client, nil }, ModelSetup{Device: "host", API: "responses", Key: "synthetic"})
	if <-received || saved {
		t.Fatal("sent model credentials to an older runner")
	}
}
