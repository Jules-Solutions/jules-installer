package gate

import (
	"errors"
	"testing"
)

// Folder trust at service start: the permit side takes its SIDs from the
// package's own constants; each deny case breaks one property.
func TestCheckGateTree(t *testing.T) {
	gateDir := Security{Path: "gate", IsDir: true, Owner: AdministratorsSID, Protected: true, Grantees: []string{LocalSystemSID, AdministratorsSID}}
	if err := CheckGateDir(gateDir); err != nil {
		t.Fatalf("setup's gate folder refused: %v", err)
	}
	if err := CheckRoot(Security{Path: "root", IsDir: true, Owner: LocalSystemSID, Grantees: []string{"S-1-5-32-545"}}); err != nil {
		t.Fatalf("a root owned by SYSTEM refused: %v", err)
	}
	if err := CheckGateFile(Security{Path: "state.json", Owner: testID.OwnerSID, Links: 1}); err != nil {
		t.Fatalf("a plain file refused: %v", err)
	}

	deny := map[string]Security{
		"reparse point":        {Path: "gate", IsDir: true, Reparse: true, Owner: AdministratorsSID, Protected: true},
		"her as owner":         {Path: "gate", IsDir: true, Owner: testID.OwnerSID, Protected: true},
		"inherited DACL":       {Path: "gate", IsDir: true, Owner: AdministratorsSID, Grantees: []string{AdministratorsSID}},
		"her granted":          {Path: "gate", IsDir: true, Owner: AdministratorsSID, Protected: true, Grantees: []string{AdministratorsSID, testID.OwnerSID}},
		"Users granted":        {Path: "gate", IsDir: true, Owner: AdministratorsSID, Protected: true, Grantees: []string{"S-1-5-32-545"}},
		"NULL DACL":            {Path: "gate", IsDir: true, Owner: AdministratorsSID, Protected: true, Grantees: []string{"S-1-1-0"}},
		"a callback allow ACE": {Path: "gate", IsDir: true, Owner: AdministratorsSID, Protected: true, Grantees: []string{AdministratorsSID}, OtherAllows: 1},
		"a file":               {Path: "gate", Owner: AdministratorsSID, Protected: true},
	}
	for name, s := range deny {
		if err := CheckGateDir(s); !errors.Is(err, ErrUntrusted) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	for name, s := range map[string]Security{
		"hard link":     {Path: "state.json", Links: 2},
		"reparse point": {Path: "config.json", Reparse: true, Links: 1},
		"a folder":      {Path: "config.json", IsDir: true},
	} {
		if err := CheckGateFile(s); !errors.Is(err, ErrUntrusted) {
			t.Errorf("file %s: %v, want refused", name, err)
		}
	}
}
