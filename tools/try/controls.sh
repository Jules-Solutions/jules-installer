# Each part taken out once; the test that names it must go red, and no other.
bad=0
run() { # <what> <the tests that must fail, each with a space behind it> <packages>
  what=$1
  want=$2
  shift 2
  out=$(go test -count=1 "$@" 2>&1)
  red=$(echo "$out" | grep -oE '^--- FAIL: [A-Za-z0-9]+' | sed 's/--- FAIL: //' | sort | tr '\n' ' ')
  if echo "$out" | grep -qE 'build failed|setup failed'; then
    echo "BAD $what: does not build"
    echo "$out" | head -20
    bad=1
  elif [ "$red" = "$want" ]; then
    echo "ok  $what: red: ${red:-none}"
  else
    echo "BAD $what: red: ${red:-none}; expected: ${want:-none}"
    echo "$out" | grep -v '^ok' | cut -c1-600 | head -40
    bad=1
  fi
  git checkout -q -- .
}
D=./internal/dllpath
C=./cmd/jules-setup
M=cmd/jules-setup/main.go
W=internal/dllpath/dllpath_windows.go
run "nothing" "" $D $C
git show v0.4.1:$M > $M
run "all of main.go's part" "TestMainLeavesItsFolderFirst TestStartsBeforeTheLibraries TestToolsComeFromThePath " $D $C
sed -i '/internal\/dllpath"/d' $M
run "the package" "TestStartsBeforeTheLibraries " $D $C
sed -i '/^\tleaveOwnFolder()/d' $M
run "main's first statement" "TestMainLeavesItsFolderFirst " $C
sed -i 's/syscall.Setenv(NoCurrentDirectory, "1")/syscall.Setenv(NoCurrentDirectory+"_", "1")/' $W
run "the switch" "TestChildrenInheritTheSwitch " $D
sed -i 's/set.Call(searchSystem32)/set.Call(0x00001000)/' $W
run "System32 alone" "TestNoVerbLoadsADLLBesideTheProgram TestSystem32Alone " $D
old() { git restore --source=v0.4.1 --worktree -- build/windows/jules-installer.exe.manifest cmd/jules-setup/rsrc_windows_amd64.syso cmd/jules-setup/rsrc_windows_arm64.syso "$@"; }
old
run "the strict manifest" "TestTheLinkedProgramRunsAsInvoker " $D $C
old $M
run "everything, the program as v0.4.1" "TestMainLeavesItsFolderFirst TestNoVerbLoadsADLLBesideTheProgram TestStartsBeforeTheLibraries TestTheLinkedProgramRunsAsInvoker TestToolsComeFromThePath " $D $C
exit $bad
