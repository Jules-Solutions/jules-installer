// Package winenv starts Windows' own programs for a process with administrator rights. Their environment is built from
// Windows' own folders, their temporary folder is one of the administrators, and they inherit nothing. The engine's
// steps, which it builds an environment for as well, get facts about the account beside it, no more.
package winenv
