package anchordownload

import "github.com/apv022/sol/sdk/go/sol"

// SolOrigin translates a caller authenticated by Sol's receiving transport.
// This only establishes identity, never the transfer capability.
func SolOrigin(caller sol.Caller) (Origin, bool) {
	if !caller.Self || caller.IsAgent() || caller.Person == "" || caller.Device == "" {
		return Origin{}, false
	}
	return Origin{Device: caller.Device, Owner: caller.Person}, true
}
