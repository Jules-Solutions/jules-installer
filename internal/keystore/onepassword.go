package keystore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/Jules-Solutions/jules-installer/internal/proc"
	"github.com/Jules-Solutions/jules-installer/internal/secret"
)

// OnePassword is her 1Password, through the 1Password CLI and the desktop
// app's CLI integration (she confirms with Windows Hello).
//
// The key reaches op only on stdin, as the value of an item JSON template:
// arguments are visible to other processes (1Password's own advice:
// "If you're assigning sensitive values, use a JSON template instead").
type OnePassword struct {
	Bin string      // op.exe, by full path (5b installs it; PATH is not refreshed)
	Run proc.Runner // proc.Exec{} for the real program
	// Log, if not nil, gets one line per call (never a value).
	Log func(format string, args ...any)
}

// apiCredential is 1Password's category of the item (API-Zugangsdaten): step
// 50 reads its first CONCEALED field.
const apiCredential = "API_CREDENTIAL"

var opID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (o *OnePassword) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// Ready implements Store: an account shows in `op account list`. An op that
// fails (no account configured, the app integration off, the app locked) is
// not ready; its error goes to the log.
func (o *OnePassword) Ready(ctx context.Context) (bool, error) {
	out, err := o.Run.Run(ctx, o.Bin, []string{"account", "list", "--format", "json"}, nil)
	if err != nil {
		return false, err
	}
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return false, nil
	}
	var accounts []json.RawMessage
	if err := json.Unmarshal(out, &accounts); err != nil {
		return false, fmt.Errorf("op account list: unreadable answer: %w", err)
	}
	return len(accounts) > 0, nil
}

// listed is one row of `op item list` (no field values).
type listed struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Vault    struct {
		ID string `json:"id"`
	} `json:"vault"`
}

// existing returns the API credential items titled ItemTitle.
func (o *OnePassword) existing(ctx context.Context) ([]listed, error) {
	out, err := o.Run.Run(ctx, o.Bin, []string{"item", "list", "--categories", "API Credential", "--format", "json"}, nil)
	if err != nil {
		return nil, err
	}
	var items []listed
	if b := bytes.TrimSpace(out); len(b) > 0 {
		if err := json.Unmarshal(b, &items); err != nil {
			return nil, fmt.Errorf("op item list: unreadable answer: %w", err)
		}
	}
	var mine []listed
	for _, it := range items {
		if it.Title == ItemTitle && it.Category == apiCredential {
			mine = append(mine, it)
		}
	}
	return mine, nil
}

// Put implements Store. It creates the item from a template on stdin, wipes
// the template and op's answer (which carries the value), and then archives
// any older item of the same title, so step 50's lookup by title finds one.
// Archive, not delete: an archived item can be restored in 1Password.
func (o *OnePassword) Put(ctx context.Context, key *secret.Secret) (Ref, error) {
	if key.Empty() {
		return "", errors.New("keystore: no key to store")
	}
	old, err := o.existing(ctx)
	if err != nil {
		return "", err
	}
	tmpl, err := template(key)
	if err != nil {
		return "", err
	}
	out, err := o.Run.Run(ctx, o.Bin, []string{"item", "create", "--tags", "jules-solutions", "--format", "json", "-"}, tmpl)
	secret.Zero(tmpl)
	defer secret.Zero(out)
	if err != nil {
		return "", err
	}
	ref, id, err := refFromAnswer(out)
	if err != nil {
		return "", err
	}
	o.logf("keystore: 1Password item %q created as %s", ItemTitle, ref)
	for _, it := range old {
		if it.ID == id || !opID.MatchString(it.ID) {
			continue
		}
		if _, err := o.Run.Run(ctx, o.Bin, []string{"item", "delete", it.ID, "--archive"}, nil); err != nil {
			return ref, fmt.Errorf("keystore: the key is stored as %s, but the older item %s could not be archived, so two items carry the title %q: %w", ref, it.ID, ItemTitle, err)
		}
		o.logf("keystore: older item %s archived", it.ID)
	}
	return ref, nil
}

// template is the item JSON for op item create, with the key as the value of
// the credential field. It is built in a byte buffer, so no string copy of the
// key is made; a key that would need JSON escaping is refused.
func template(key *secret.Secret) ([]byte, error) {
	k := key.Bytes()
	for _, c := range k {
		if c < 0x21 || c > 0x7e || c == '"' || c == '\\' {
			return nil, errors.New("keystore: the key holds a character a key never has")
		}
	}
	head := `{"title":"` + ItemTitle + `","category":"` + apiCredential + `","fields":[{"id":"credential","type":"CONCEALED","label":"credential","value":"`
	tail := `"}]}`
	buf := make([]byte, 0, len(head)+len(k)+len(tail))
	buf = append(buf, head...)
	buf = append(buf, k...)
	buf = append(buf, tail...)
	return buf, nil
}

// refFromAnswer reads the vault, item and first CONCEALED field ids from op
// item create's answer, the way step 50 builds its reference.
func refFromAnswer(out []byte) (Ref, string, error) {
	var a struct {
		ID    string `json:"id"`
		Vault struct {
			ID string `json:"id"`
		} `json:"vault"`
		Fields []struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(out, &a); err != nil {
		return "", "", fmt.Errorf("op item create: unreadable answer: %w", err)
	}
	field := ""
	for _, f := range a.Fields {
		if f.Type == "CONCEALED" {
			field = f.ID
			break
		}
	}
	for _, id := range []string{a.Vault.ID, a.ID, field} {
		if !opID.MatchString(id) {
			return "", "", fmt.Errorf("op item create: answer without a usable vault, item or concealed field id (%q)", id)
		}
	}
	return Ref("op://" + a.Vault.ID + "/" + a.ID + "/" + field), a.ID, nil
}

// Check implements Store: `op read --no-newline <ref>` must give back the key.
// The answer is compared in constant time and wiped; it is never returned.
func (o *OnePassword) Check(ctx context.Context, ref Ref, key *secret.Secret) error {
	out, err := o.Run.Run(ctx, o.Bin, []string{"read", "--no-newline", string(ref)}, nil)
	defer secret.Zero(out)
	if err != nil {
		return err
	}
	if !key.Equal(bytes.TrimRight(out, "\r\n")) {
		return ErrMismatch
	}
	return nil
}

// Find returns the reference of her key's item when an earlier run stored it (a resumed run, which has no key in
// memory): the one API credential item titled ItemTitle, its first CONCEALED field, read from `op item get`'s
// answer by id only. The answer carries the value; it is wiped and never returned. No item: an empty Ref and no
// error.
func (o *OnePassword) Find(ctx context.Context) (Ref, error) {
	items, err := o.existing(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case len(items) == 0:
		return "", nil
	case len(items) > 1:
		return "", fmt.Errorf("keystore: %d items carry the title %q", len(items), ItemTitle)
	}
	it := items[0]
	if !opID.MatchString(it.ID) || !opID.MatchString(it.Vault.ID) {
		return "", fmt.Errorf("keystore: op item list: unusable ids for %q", ItemTitle)
	}
	out, err := o.Run.Run(ctx, o.Bin, []string{"item", "get", it.ID, "--vault", it.Vault.ID, "--format", "json"}, nil)
	defer secret.Zero(out)
	if err != nil {
		return "", err
	}
	ref, _, err := refFromAnswer(out)
	if err != nil {
		return "", err
	}
	o.logf("keystore: her key is in 1Password as %s (an earlier run stored it)", ref)
	return ref, nil
}
