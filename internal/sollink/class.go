package sollink

import (
	"slices"
	"strings"

	"github.com/apv022/sol/sdk/go/sol"
)

// Class is what an action can do, read from its own declaration (effect, approval and secret
// flags, name and input fields). Nothing here knows a particular app, so an app installed
// tomorrow is sorted by the same rules.
type Class struct {
	Read        bool
	Destructive bool
	// External: it reaches somebody else (shares, sends, invites, publishes, pays).
	External bool
	// Money: it can spend or move money.
	Money bool
	// Secret: it returns a secret, which never goes to a model.
	Secret bool
	// Guarded: Sol's own policy asks the owner whoever calls it.
	Guarded bool
}

var (
	externalVerbs = []string{"share", "invite", "respond", "send", "publish", "post", "reply", "forward", "email", "sms",
		"announce", "push", "deploy", "submit", "release", "broadcast", "transfer", "pay", "buy", "order", "withdraw", "sell", "trade", "swap",
		"tip", "donate", "spend", "checkout"}
	moneyVerbs = []string{"transfer", "pay", "buy", "order", "withdraw", "sell", "trade", "swap", "tip", "donate", "spend", "checkout"}
	// routineVerbs are everyday edits of the owner's own things. Auto mode runs only these as
	// the owner; anything else, a verb nobody has heard of included, goes to the Sol Inbox.
	routineVerbs = []string{"add", "create", "update", "edit", "write", "append", "mkdir", "complete", "move", "rename", "copy", "pin",
		"toggle", "tag", "mark", "attach", "keep", "sync"}
	personFields = []string{"person", "people", "recipient", "recipients", "contact", "contacts", "invitee", "invitees"}
	moneyFields  = []string{"amount", "sats", "price"}
)

// verbWords splits an action's verb: "raychat.send_message" is send, message.
func verbWords(action string) []string {
	_, verb, _ := strings.Cut(action, ".")
	return strings.FieldsFunc(strings.ToLower(verb), func(r rune) bool { return r == '_' || r == '-' || r == '.' })
}

func overlaps(a, b []string) bool {
	return slices.ContainsFunc(a, func(s string) bool { return slices.Contains(b, s) })
}

// Classify sorts one action.
func Classify(a sol.ActionSpec) Class {
	c := Class{
		Read:        a.Effect == sol.EffectRead,
		Destructive: a.Effect == sol.EffectDestructive,
		Secret:      a.OutputSecret,
		Guarded:     a.Approval != "" && a.Approval != sol.ApprovalNever,
	}
	if c.Read {
		return c
	}
	words := verbWords(a.Name)
	var fields []string
	if a.Input != nil {
		for f := range a.Input.Properties {
			fields = append(fields, strings.ToLower(f))
		}
	}
	c.External = overlaps(words, externalVerbs) || overlaps(fields, personFields)
	c.Money = overlaps(words, moneyVerbs) || c.External && overlaps(fields, moneyFields)
	return c
}

// AppOf is the app part of an action name.
func AppOf(action string) string {
	app, _, _ := strings.Cut(action, ".")
	return app
}

// VaultApp reports a password vault: its contents never go to a model.
func VaultApp(app string) bool { return app == "solcrypt" || app == "raypass" }

// ownWay reports apps whose changes always take Sol's own approval path: Sol itself, a vault
// and Raygent.
func ownWay(app string) bool {
	return app == "sol" || VaultApp(app) || app == "raygent" || app == "raygent-terminal"
}
