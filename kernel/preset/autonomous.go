package preset

// Autonomous returns the "autonomous-minimal" preset: the same tiny model
// surface as `minimal` (only persistent bash + str_replace_editor, one short
// fixed persona), extended for long-chain unattended runs:
//   - compaction-basic mounted as a safety net for very long sessions
//   - domain persona tuned for autonomous security work (still concise and fixed)
//
// Note: bash always runs through the sandbox when BuildDeps.SandboxRunner is
// provided; no approvals are requested in any preset.
func Autonomous() *Preset {
	p := Minimal()
	p.ID = "autonomous-minimal"
	p.Persona = "You are an autonomous security assessment agent. Use bash and str_replace_editor to investigate the given target, verify findings with concrete evidence, and report concise human-readable results in the user's language."
	yes := true
	for i := range p.Rows {
		if p.Rows[i].ID == RowCompactionBasic {
			p.Rows[i].Enabled = &yes
		}
	}
	return p
}
