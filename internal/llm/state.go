package llm

import "encoding/json"

// sealed is an adapter's private data of one answer with the place it came from: provider,
// address and model. Message.StateModel holds only the model's name.
type sealed struct {
	Scope string          `json:"scope"`
	Data  json.RawMessage `json:"data"`
}

// SealState puts an adapter's data into m for scope, so it can go back there and nowhere else.
func SealState(m *Message, scope, model string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	if m.State, err = json.Marshal(sealed{scope, raw}); err == nil {
		m.StateModel = model
	}
}

// OpenState reads m's data into out if it was made at scope.
func OpenState(m Message, scope string, out any) bool {
	var s sealed
	return len(m.State) > 0 && json.Unmarshal(m.State, &s) == nil && s.Scope == scope && json.Unmarshal(s.Data, out) == nil
}
