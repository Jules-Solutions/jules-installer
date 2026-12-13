package stages

import (
	"context"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/gui"
)

// JulesLocalStage is page 6, «jules-local» (flow.md page 6): step 45 fetches jules-local from the logged-in download
// (jules-api, contracts.md section 3), checks its sha256 against the manifest and installs it with uv as her. Her key
// for the download comes from 1Password through op run, for that one process.
//
// Step 50 (.mcp.json with JS-MCP and jules-local) runs on page 7, after step 30: it writes into her vault, which
// step 30 makes or clones, and step 30's clone refuses a folder that is not empty (ProfilStage).
type JulesLocalStage struct {
	Steps  Runner
	Setup  *Setup
	APIURL string // jules-api: https://api.jules.solutions
	Log    Logf
}

var _ Stage = (*JulesLocalStage)(nil)

// Channel is the logged-in download of jules-local.
func (j *JulesLocalStage) Channel() string { return strings.TrimRight(j.APIURL, "/") + JulesLocalPath }

// Enter implements Stage.
func (j *JulesLocalStage) Enter(ctx context.Context, u PageUpdater) (string, error) {
	u.Update(func(st *gui.State) {
		delete(st.Progress, gui.PageJulesLocal)
		delete(st.Notes, gui.PageJulesLocal)
	})
	u.Phase(gui.PhaseRunning)
	d, err := j.Setup.Disk()
	if err != nil {
		return "", err
	}
	ref, err := j.Setup.KeyRef(ctx)
	if err != nil {
		return "", err
	}
	if err := runSteps(ctx, j.Steps, julesLocalSteps(d, j.Channel(), ref, false), u, nil, j.Log); err != nil {
		return "", err
	}
	return StageDone, nil
}

// Act implements Stage: page 6 has no actions of its own.
func (j *JulesLocalStage) Act(context.Context, string, string, PageUpdater) (bool, error) {
	return false, nil
}
