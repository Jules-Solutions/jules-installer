//go:build !windows

package main

// Alternate data streams, reparse points and short names are Windows' own.
// Extended attributes, the nearest thing elsewhere, are not read: the scan is
// for her Windows PC.

func streams(string) ([]string, error) { return nil, nil }

func plantStream(string, string, []byte) (bool, error) { return false, nil }

func irregular(string) (link bool, why string) { return false, "an irregular file" }

func longName(p string) (string, error) { return p, nil }

func verbatim(p string) string { return p }

func plain(p string) string { return p }
