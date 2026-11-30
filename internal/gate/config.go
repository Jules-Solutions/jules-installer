package gate

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
)

// LoadConfig reads the gate's config.json, written by setup (t32), and
// checks it: both SIDs are SIDs, the offered modes are real, and the
// fingerprint names a start type. A config that fails any check keeps the
// service from starting, and sshd cannot start without it.
func LoadConfig(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

// Validate checks a config.
func (c Config) Validate() error {
	if !ValidAccountSID(c.OwnerSID) {
		return fmt.Errorf("owner_sid %q is not an account's SID", c.OwnerSID)
	}
	if !ValidAccountSID(c.SupportSID) {
		return fmt.Errorf("support_sid %q is not an account's SID", c.SupportSID)
	}
	if c.OwnerSID == c.SupportSID {
		return fmt.Errorf("owner_sid and support_sid are the same account")
	}
	if len(c.Offered) == 0 {
		return fmt.Errorf("offered names no mode")
	}
	for _, m := range c.Offered {
		if m != ModeAufAnfrage && m != ModeStaendig {
			return fmt.Errorf("offered mode %q is not auf-anfrage or staendig", m)
		}
	}
	if c.Baseline.SshdStartType == "" {
		return fmt.Errorf("baseline has no sshd start type")
	}
	return nil
}

// eventXML is the part of a rendered Windows event the gate reads.
type eventXML struct {
	System struct {
		EventRecordID uint64 `xml:"EventRecordID"`
	} `xml:"System"`
	EventData struct {
		Data []string `xml:"Data"`
	} `xml:"EventData"`
}

// ParseEventXML reads a rendered event (EvtRender, EvtRenderEventXml): its
// record id and the text of its Data fields. OpenSSH's events carry the log
// line in a Data field; prototype row P7 records the verbatim XML.
func ParseEventXML(s string) (recordID uint64, data []string, err error) {
	var e eventXML
	if err := xml.Unmarshal([]byte(s), &e); err != nil {
		return 0, nil, err
	}
	return e.System.EventRecordID, e.EventData.Data, nil
}
