package gate

// CloseOrder is the order in which the gate ends access: on "fertig", her
// Sperren or Trennen, a deaf watch, an unreachable helper and at every
// re-assert of "zu".
//
// The spoke's order (support-gate.md, States, "Trennen"): rule off,
// jules-support's processes ended, sshd stopped. Prototype row P8 measures
// which step ends a running session soonest; its answer changes only this
// line and the test that pins it.
var CloseOrder = []ActionKind{ActRuleOff, ActEndSupportProcesses, ActSshdStop}

// OpenOrder is the order in which the gate opens access: sshd first, so the
// port answers by the time the rule lets Jules reach it.
var OpenOrder = []ActionKind{ActSshdStart, ActRuleOn}

func closeActions() []Action { return kinds(CloseOrder) }

func openActions() []Action { return kinds(OpenOrder) }

func kinds(ks []ActionKind) []Action {
	out := make([]Action, 0, len(ks))
	for _, k := range ks {
		out = append(out, Action{Kind: k})
	}
	return out
}
