package support

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/Jules-Solutions/jules-installer/internal/gate"
)

// The scheduled tasks. The guard lives in the gate's own folder, so the removal can take every task in it (removal
// step 8: never a fixed list, a task added later goes too). The profile task of the removal has a folder of its own,
// because the removal takes the gate's; it takes that folder away itself when it is done. Every folder is made anew for
// its task, for SYSTEM and the Administrators only (PrepareTaskFolder).
const (
	TaskFolder         = gate.GuardTaskFolder
	SetupTaskFolder    = TaskFolder + " Einrichtung" // setup's own one-shot tasks; empty and gone after each
	GuardTaskName      = gate.GuardTaskName
	ProfileTaskName    = "Jules Fernwartung Profil entfernen"
	ProfileTaskFolder  = TaskFolder + " Neustart"
	guardEvery         = "PT1M"
	guardTimeLimit     = "PT1M" // a hung guard never holds back the next run (VM session 2)
	profileTimeLimit   = "PT5M"
	systemSID          = "S-1-5-18"
	taskSchemaVersion  = "1.2"
	taskSchemaNS       = "http://schemas.microsoft.com/windows/2004/02/mit/task"
	guardStartBoundary = "2026-01-01T00:00:00"
)

// GuardTaskXML is the guard task (support-gate.md, Parts): SYSTEM, every minute (a time trigger repeating without
// end, which runs on after a reboot and catches up with StartWhenAvailable), on battery too, MultipleInstances Parallel
// and a one-minute time limit (VM session 2: with IgnoreNew a hung guard would hold back the next runs), running
// "<exe> gate guard" from %ProgramFiles%.
func GuardTaskXML(exe string) (string, error) {
	if err := checkTaskExe(exe); err != nil {
		return "", err
	}
	t := task{
		Version: taskSchemaVersion, XMLNS: taskSchemaNS,
		Info: info{Description: "Jules Fernwartung: schliesst den Zugang, wenn sshd läuft und das Tor nicht antwortet."},
		Triggers: triggers{
			Time: &timeTrigger{Enabled: true, StartBoundary: guardStartBoundary, Repetition: &repetition{Interval: guardEvery, StopAtDurationEnd: false}},
		},
		Principals: principals{Principal: principal{ID: "Author", UserID: systemSID, RunLevel: "HighestAvailable"}},
		Settings: settings{
			MultipleInstancesPolicy:    "Parallel",
			DisallowStartIfOnBatteries: false,
			StopIfGoingOnBatteries:     false,
			AllowHardTerminate:         true,
			StartWhenAvailable:         true,
			AllowStartOnDemand:         true,
			Enabled:                    true,
			ExecutionTimeLimit:         guardTimeLimit,
			Priority:                   4,
			IdleSettings:               idleSettings{StopOnIdleEnd: false, RestartOnIdle: false},
		},
		Actions: actions{Context: "Author", Exec: execAction{Command: exe, Arguments: "gate guard"}},
	}
	return marshalTask(t)
}

// ProfileTaskXML is the removal's one-shot boot task (removal step 3): at the next boot, as SYSTEM, it deletes
// jules-support's profile by SID, then itself and its folder once the profile is gone. Its command is inline (no script
// file at run time), encoded, so no quoting reaches the SID, which must be an account SID.
func ProfileTaskXML(powershell, sid string) (string, error) {
	if err := checkTaskExe(powershell); err != nil {
		return "", err
	}
	if !accountSID.MatchString(sid) {
		return "", fmt.Errorf("%q is not an account SID", sid)
	}
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$p = Get-CimInstance Win32_UserProfile -Filter "SID='%s'"
if ($p) { Remove-CimInstance -InputObject $p }
if (-not (Get-CimInstance Win32_UserProfile -Filter "SID='%[1]s'")) {
  $s = New-Object -ComObject Schedule.Service; $s.Connect()
  $s.GetFolder('%s').DeleteTask('%s', 0)
  $s.GetFolder('\').DeleteFolder('%s', 0)
}`,
		sid, ProfileTaskFolder, ProfileTaskName, strings.TrimPrefix(ProfileTaskFolder, `\`))
	t := task{
		Version: taskSchemaVersion, XMLNS: taskSchemaNS,
		Info:       info{Description: "Jules Fernwartung: entfernt das Profil des Kontos jules-support beim Neustart, dann sich selbst."},
		Triggers:   triggers{Boot: &bootTrigger{Enabled: true}},
		Principals: principals{Principal: principal{ID: "Author", UserID: systemSID, RunLevel: "HighestAvailable"}},
		Settings: settings{
			MultipleInstancesPolicy: "IgnoreNew", DisallowStartIfOnBatteries: false, StopIfGoingOnBatteries: false,
			AllowHardTerminate: true, StartWhenAvailable: true, AllowStartOnDemand: true, Enabled: true,
			ExecutionTimeLimit: profileTimeLimit, Priority: 7,
			IdleSettings: idleSettings{StopOnIdleEnd: false, RestartOnIdle: false},
		},
		Actions: actions{Context: "Author", Exec: execAction{Command: powershell,
			Arguments: "-NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand " + EncodeCommand(script)}},
	}
	return marshalTask(t)
}

func checkTaskExe(exe string) error {
	if len(exe) < 4 || exe[1] != ':' || exe[2] != '\\' || strings.ContainsAny(exe, "\"\r\n") {
		return fmt.Errorf("%q is not an absolute program path", exe)
	}
	return nil
}

func marshalTask(t task) (string, error) {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-16"?>` + "\n")
	enc := xml.NewEncoder(&b)
	enc.Indent("", "  ")
	if err := enc.Encode(t); err != nil {
		return "", err
	}
	return b.String(), nil
}

type task struct {
	XMLName    xml.Name   `xml:"Task"`
	Version    string     `xml:"version,attr"`
	XMLNS      string     `xml:"xmlns,attr"`
	Info       info       `xml:"RegistrationInfo"`
	Triggers   triggers   `xml:"Triggers"`
	Principals principals `xml:"Principals"`
	Settings   settings   `xml:"Settings"`
	Actions    actions    `xml:"Actions"`
}

type info struct {
	Description string `xml:"Description"`
}

type triggers struct {
	Boot *bootTrigger `xml:"BootTrigger,omitempty"`
	Time *timeTrigger `xml:"TimeTrigger,omitempty"`
}

type bootTrigger struct {
	Enabled    bool        `xml:"Enabled"`
	Repetition *repetition `xml:"Repetition,omitempty"`
}

type timeTrigger struct {
	Enabled       bool        `xml:"Enabled"`
	StartBoundary string      `xml:"StartBoundary"`
	Repetition    *repetition `xml:"Repetition,omitempty"`
}

type repetition struct {
	Interval          string `xml:"Interval"`
	StopAtDurationEnd bool   `xml:"StopAtDurationEnd"`
}

type principals struct {
	Principal principal `xml:"Principal"`
}

type principal struct {
	ID       string `xml:"id,attr"`
	UserID   string `xml:"UserId"`
	RunLevel string `xml:"RunLevel"`
}

type settings struct {
	MultipleInstancesPolicy    string       `xml:"MultipleInstancesPolicy"`
	DisallowStartIfOnBatteries bool         `xml:"DisallowStartIfOnBatteries"`
	StopIfGoingOnBatteries     bool         `xml:"StopIfGoingOnBatteries"`
	AllowHardTerminate         bool         `xml:"AllowHardTerminate"`
	StartWhenAvailable         bool         `xml:"StartWhenAvailable"`
	IdleSettings               idleSettings `xml:"IdleSettings"`
	AllowStartOnDemand         bool         `xml:"AllowStartOnDemand"`
	Enabled                    bool         `xml:"Enabled"`
	ExecutionTimeLimit         string       `xml:"ExecutionTimeLimit"`
	Priority                   int          `xml:"Priority"`
}

type idleSettings struct {
	StopOnIdleEnd bool `xml:"StopOnIdleEnd"`
	RestartOnIdle bool `xml:"RestartOnIdle"`
}

type actions struct {
	Context string     `xml:"Context,attr"`
	Exec    execAction `xml:"Exec"`
}

type execAction struct {
	Command   string `xml:"Command"`
	Arguments string `xml:"Arguments"`
}
