// Package rows holds the commands the adversarial review of #226 found, shared
// by the unit tests of cloneroot and by the test that drives the built
// guard-bash binary. It is test data: nothing outside a _test.go file imports it.
package rows

// Row is one command and the working directory the hook payload carries.
type Row struct{ Name, Cmd, Cwd string }

const (
	Home  = "/Users/someone"
	Root  = Home + "/Documents/VCS/GIT/localhost"
	Clone = Root + "/go-x-y"
	// FindT is the find of the 03:01 incident.
	FindT = Root + " -maxdepth 1 -name 'go-zpkg*'"
)

// Refused lists commands that list the root: each must be refused.
var Refused = []Row{
	// F1: quotes and line continuations.
	{"F1 continuation before the pattern", "find " + Root + " \\\n  -maxdepth 1 -name 'go-zpkg*'", ""},
	{"F1 a quoted semicolon", "find " + Root + " ! -name ';' -name 'go-zpkg*'", ""},
	{"F1 continuation inside the path", "ls -d ~/Documents/VCS/GIT/local\\\nhost/go-zpkg-*", ""},
	// F2: the working directory.
	{"F2 .. from a clone", "ls -d ../go-zpkg-*", Clone},
	{"F2 bare glob in the root", "ls -d go-zpkg-*", Root},
	{"F2 find . in the root", "find . -maxdepth 1 -name 'go-zpkg*'", Root},
	{"F2 find .. from a clone", "find .. -name 'go-zpkg*'", Clone},
	{"F2 fd in the root", "fd go-zpkg", Root},
	{"F2 cd into a clone then ..", "cd " + Clone + " && ls -d ../go-zpkg-*", ""},
	{"F2 cd into a clone, cd .., bare", "cd " + Clone + " && cd .. && ls -d go-zpkg-*", ""},
	// F3: the root spelled another way.
	{"F3 quoted $HOME then path", `ls -d "$HOME"/Documents/VCS/GIT/localhost/go-zpkg-*`, ""},
	{"F3 quoted root, star outside", `ls -d "$HOME/Documents/VCS/GIT/localhost"/go-zpkg-*`, ""},
	{"F3 quoted segment", `ls -d ~/Documents/VCS/GIT/"localhost"/go-zpkg-*`, ""},
	{"F3 backslash in a segment", `ls -d ~/Documents/VCS/GIT/localhos\t/go-zpkg-*`, ""},
	{"F3 glob one segment earlier", "ls -d ~/Documents/VCS/GIT/local*/go-zpkg-*", ""},
	{"F3 glob segments all the way", "ls -d ~/*/VCS/GIT/*/go-zpkg-*", ""},
	{"F3 braces", "ls -d ~/Documents/VCS/GIT/{localhost,}/go-zpkg-*", ""},
	{"F3 lower case", "ls -d ~/documents/vcs/git/localhost/go-zpkg-*", ""},
	{"F3 ~user", "ls -d ~someone/Documents/VCS/GIT/localhost/go-zpkg-*", ""},
	// Round 4: the braces of a quoted ${HOME} were folded to `_`, so the word
	// read as the unknown variable $_HOME_ and was skipped.
	{"R4 unquoted ${HOME}", "ls -d ${HOME}/Documents/VCS/GIT/localhost/go-zpkg-*", ""},
	{"R4 quoted ${HOME}", `ls -d "${HOME}"/Documents/VCS/GIT/localhost/go-zpkg-*`, ""},
	{"R4 quoted ${HOME} in a clone", `ls -d "${HOME}"/Documents/VCS/GIT/localhost/go-zpkg-*`, Clone},
	{"R4 quoted ${HOME} with the root inside the quotes", `ls -d "${HOME}/Documents/VCS/GIT/localhost"/go-zpkg-*`, ""},
	{"R4 quoted ${HOME:?}", `ls -d "${HOME:?}"/Documents/VCS/GIT/localhost/go-zpkg-*`, ""},
	{"R4 quoted ${HOME:-x,y}", `ls -d "${HOME:-x,y}"/Documents/VCS/GIT/localhost/go-zpkg-*`, ""},
	{"R4 quoted braced variable the line assigned", `R=` + Root + `; ls -d "${R}"/go-zpkg-*`, ""},
	{"R4 arithmetic-looking subshell", "((cd /var); ls go-zpkg-*)", Root},
	{"F3 ${HOME:-x}", "ls -d ${HOME:-x}/Documents/VCS/GIT/localhost/go-zpkg-*", ""},
	{"F3 variable", "R=" + Root + "; ls -d $R/go-zpkg-*", ""},
	{"F3 variable braces", "R=" + Root + " && ls -d ${R}/go-zpkg-*", ""},
	{"F3 find, quoted $HOME", `find "$HOME"/Documents/VCS/GIT/localhost -maxdepth 1 -name 'go-zpkg*'`, ""},
	{"F3 find, lower case", "find ~/documents/vcs/git/localhost -maxdepth 1 -name 'go-zpkg*'", ""},
	{"F3 cd, quoted $HOME", `cd "$HOME"/Documents/VCS/GIT/localhost && ls go-zpkg-*`, ""},
	{"F3 cd, lower case", "cd ~/documents/vcs/git/localhost && ls -d go-zpkg-*", ""},
	{"F3 cd to a variable", "D=" + Root + "; cd $D && ls -d go-zpkg-*", ""},
	{"F3 $PWD after cd", "cd " + Root + " && ls -d $PWD/go-zpkg-*", ""},
	// F4: find behind other words.
	{"F4 command substitution", "echo $(find " + FindT + ")", ""},
	{"F4 assignment of a substitution", "x=$(find " + FindT + ")", ""},
	{"F4 backticks", "echo `find " + FindT + "`", ""},
	{"F4 substitution in double quotes", `echo "$(find ` + FindT + `)"`, ""},
	{"F4 if", "if find " + FindT + "; then true; fi", ""},
	{"F4 bang", "! find " + FindT, ""},
	{"F4 timeout", "timeout 30 find " + FindT, ""},
	{"F4 nice", "nice -n 5 find " + FindT, ""},
	{"F4 sudo -n", "sudo -n find " + FindT, ""},
	{"F4 xargs", "xargs find " + FindT, ""},
	{"F4 backslash command", "\\find " + FindT, ""},
	{"F4 quoted command", "'find' " + FindT, ""},
	{"F4 gfind", "gfind " + FindT, ""},
	{"F4 absolute command", "/usr/bin/find " + FindT, ""},
	{"F4 BSD -s", "find -s " + FindT, ""},
	{"F4 BSD -x", "find -x " + Root + " -name 'go-zpkg*'", ""},
	{"F4 BSD -E", "find -E " + Root + " -regex '.*/go-zpkg[^/]*'", ""},
	{"F4 BSD -f", "find -f " + Root + " -- -name 'go-zpkg*'", ""},
	{"F4 depth inside -exec", "find " + Root + " -name 'go-zpkg*' -exec echo -maxdepth 0 {} +", ""},
	{"F4 -lname", "find " + Root + " -maxdepth 1 -lname 'go-zpkg*'", ""},
	{"F4 two depths, the larger counts", "find " + Root + " -maxdepth 0 -maxdepth 3 -name 'go-*'", ""},
	// F5: cd and where it stands.
	{"F5 if cd", "if cd " + Root + "; then ls go-zpkg-*; fi", ""},
	{"F5 bang cd", "! cd " + Root + " || ls go-zpkg-*", ""},
	{"F5 builtin cd", "builtin cd " + Root + " && ls go-zpkg-*", ""},
	{"F5 command cd", "command cd " + Root + " && ls go-zpkg-*", ""},
	{"F5 bash -c", "bash -c 'cd " + Root + " && ls go-zpkg-*'", ""},
	{"F5 sh -lc", "sh -lc 'ls -d " + Root + "/go-zpkg-*'", ""},
	{"F5 eval", "eval \"ls -d " + Root + "/go-zpkg-*\"", ""},
	{"F5 nested subshells", "( (cd " + Root + " && ls go-zpkg-*) )", ""},
	{"F5 quoted prefix, bare star", "cd " + Root + ` && ls -d "go-zpkg-"*`, ""},
	{"F5 env -C", "env -C " + Root + " ls go-zpkg-*", ""},
	{"F5 xargs bash -c", "echo x | xargs bash -c 'ls -d " + Root + "/go-zpkg-*'", ""},
	// F6: fd.
	{"F6 --base-directory", "fd --base-directory " + Root + " -d 1 go-zpkg", ""},
	{"F6 --base-directory=", "fd --base-directory=" + Root + " go-zpkg", ""},
	{"F6 --search-path=", "fd --search-path=" + Root + " -d 1 go-zpkg", ""},
	{"F6 -x before the pattern", "fd -d 1 -x echo {} \\; go-zpkg " + Root, ""},
	{"F6 the larger depth counts", "fd -d 0 --max-depth=5 go-zpkg " + Root, ""},
	{"F6 empty pattern", "fd '' " + Root, ""},
	{"F6 no pattern, search-path, type, depth", "fd --search-path " + Root + " -t d --max-depth 1", ""},
	{"F6 no pattern, search-path", "fd --search-path " + Root, ""},
	{"F6 no pattern in the root", "fd -t d", Root},
	{"F6 base-directory with a trailing dash pattern", "fd --base-directory " + Root + " go-zpkg-", ""},
	{"F6 -d1 spelled attached, deeper", "fd -d2 go-zpkg " + Root, ""},
	{"F5 env --chdir=", "env --chdir=" + Root + " ls go-zpkg-*", ""},
	{"F3 ~+ after cd", "cd " + Root + " && ls -d ~+/go-zpkg-*", ""},
	{"F6 -X ends the arguments", "fd go-zpkg -X ls", Root},
	{"F6 a depth that is not a number", "fd -d x go-zpkg " + Root, ""},
	{"F4 find -D then the root", "find -D tree " + Root + " -name 'go-*'", ""},
	// Second batch: inner quotes, exact -name.
	{"B2 single-quoted root then glob", "ls -d '" + Root + "'/go-*", ""},
	{"B2 quoted tail of a tilde path", `ls -d ~/"Documents/VCS/GIT/localhost"/go-*`, ""},
	{"B2 quoted prefix of the glob after cd", "cd " + Root + ` && ls "go-zpkg-"*`, ""},
	{"B2 find with an exact name", "find " + Root + " -name README.md", ""},
	// F7: a heredoc that feeds a shell.
	{"F7 bash heredoc", "bash <<'EOF'\nls -d " + Root + "/go-zpkg-*\nEOF", ""},
}

// Allowed lists text about the pattern, a quoted pattern handed to another
// program, and lookalikes that list nothing: none may be refused.
var Allowed = []Row{
	{"F9 priorart prose", `priorart --repo go-gitsafe/gitsafe "refuse ls ` + Root + `/go-* at the root"`, ""},
	{"F9 recur --gate prose", `recur --memory m --accept lesson --gate "guard-bash cloneroot refuses ` + Root + `/go-*"`, ""},
	{"F9 escaped star in a pattern", "git grep -n '" + Root + "/go-zpkg-\\*'", ""},
	{"F9 escaped star in a path", "ls -d " + Root + "/go-zpkg-\\*", ""},
	{"F9 commit message after cd", `cd ` + Root + ` && git -C go-x-y commit -m "is it fixed now?"`, ""},
	{"F9 grep pattern after cd", `cd ` + Root + ` && git -C go-x-y grep -n "func [A-Z]"`, ""},
	{"F9 commit message in the root", `git commit -m "is it fixed now?"`, Root},
	{"F9 commit message with a quoted path inside", `git commit -m "the rule refuses ls ` + Root + `/go-*"`, Clone},
	{"F9 comment", "ls # " + Root + "/go-zpkg-*", ""},
	{"F2 glob in the clone", "ls *.go", Clone},
	{"F2 .. from a clone, exact name", "ls -d ../go-gitsafe-gitsafe", Clone},
	{"F2 glob in a clone below the root", "ls -d ../go-x-y/*", Clone},
	{"F2 cwd elsewhere", "ls -d go-zpkg-*", "/var/log"},
	{"F4 a find in one clone behind timeout", "timeout 30 find " + Clone + " -name '*.go'", ""},
	{"F4 depth stops above the root", "nice -n 5 find ~ -maxdepth 3 -name 'Doc*'", ""},
	{"F4 -exec holds its own depth, find has one", "find " + Root + " -maxdepth 0 -name 'x*' -exec echo -maxdepth 5 {} +", ""},
	{"F4 echo of the word behind sudo operand", "sudo echo find " + Root + " -name 'a*'", ""},
	{"F5 bash -c on a clone", "bash -c 'ls " + Clone + "/*.go'", ""},
	{"F5 bash -c prose", "bash -c 'echo hello'", ""},
	{"F5 env -C a clone", "env -C " + Clone + " ls *.go", ""},
	{"F6 base-directory is a clone", "fd --base-directory " + Clone + " go-zpkg", ""},
	{"F7 cat heredoc", "cat <<'EOF'\nls -d " + Root + "/go-zpkg-*\nEOF", ""},
	{"F7 heredoc with an unrelated shell word", "bash x.sh && cat <<'EOF'\nok\nEOF", ""},
	{"F3 variable that is a clone", "R=" + Clone + "; ls -d $R/*", ""},
	{"F3 variable reassigned", "R=" + Root + "; R=/var/log; ls -d $R/go-*", ""},
	{"F3 braces without a comma", "ls -d ~/Documents/VCS/GIT/localhost/go-x-y/{a}/*", ""},
	{"F3 quoted brace", "ls -d '" + Root + "/go-x-y/{a,b}'", ""},
	{"F3 a glob segment that is not the root", "ls -d ~/Documents/VCS/GIT/zz*/go-*", ""},
	{"B5 ghissue body prose", `ghissue -b "see ls -d ` + Root + `/go-* in the log" --new`, ""},
	{"B5 git commit prose", `git commit -m "ls ` + Root + `/go-* is refused"`, ""},
	{"B5 echo prose", `echo 'ls -d ` + Root + `/go-*'`, ""},
	{"B5 grep escaped star", `grep -n "` + Root + `/go-\*" notes.txt`, ""},
	{"B6 fd -d1 above the root", "fd -d1 go-zpkg ~/Documents", ""},
	{"B6 fd --max-depth=1 above the root", "fd --max-depth=1 go-zpkg ~/Documents/VCS", ""},
	{"B6 fd --version in the root", "fd --version", Root},
	{"~+ with no cwd", "ls -d ~+/go-*", ""},
	{"$PWD with no cwd", "ls -d $PWD/go-*", ""},
	{"unterminated ${", "ls -d ${HOME/go-*", ""},
	{"quoted ${HOME}x is not a path under it", `ls -d "${HOME}x"/go-*`, ""},
	{"quoted ${HOME}.x is not a path under it", `ls -d "${HOME}.x"/../Documents/VCS/GIT/localhost/go-zpkg-*`, ""},
	{"${HOME}x is not a path under it", "ls -d ${HOME}x/go-*", ""},
	{"find with an empty directory", "find '' -name 'g*'", ""},
	{"find with flags only", "find -s", ""},
	{"fd base-directory with a relative search path", "fd main go-x-y --base-directory " + Root, ""},
	{"quoted absolute word holding a space is prose", `ls "` + Root + `/go-* is the glob"`, ""},
	{"$HOME followed by a dot is another variable's text", "ls -d $HOME.x/../Documents/VCS/GIT/localhost/go-zpkg-*", ""},
	{"${HOME} followed by a dot is not a path under it", "ls -d ${HOME}.x/../Documents/VCS/GIT/localhost/go-zpkg-*", ""},
	{"unterminated quote", "echo 'unterminated " + Root + "/go-*", ""},
	{"unterminated double quote with a substitution", `echo "$(ls`, ""},
}
