package main

import (
	"os"
	"time"
)

// Ends with code 7, after WAIT (a duration) when that is set.
func main() {
	d, _ := time.ParseDuration(os.Getenv("WAIT"))
	time.Sleep(d)
	os.Exit(7)
}
