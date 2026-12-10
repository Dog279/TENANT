package procprotect

// psAbsoluteModules is the first statement of every script Tenant hands to
// Windows PowerShell. It leaves only absolute folders in the module search
// path: a drive and a slash, or a network path.
//
// Windows PowerShell 5.1 builds that path itself at start, and puts the
// account's own module folder first, under its Documents folder. An account
// with no Documents folder (SYSTEM, which a service runs as) gets the bare
// relative entry `WindowsPowerShell\Modules`, and a relative entry is looked
// up from the directory the command runs in. A command name Windows does not
// have then loads a module of that name from whatever folder the command was
// started in, and runs it (TEN-642). Setting the variable in the child's
// environment does not help: PowerShell adds the entry back when what it
// inherits is the machine's own value. That is also why the value set here
// ends with one more `;`: a PowerShell the script itself starts inherits a
// value that is not the machine's, and leaves it as it is. Both were measured
// on Windows Server 2025 (PowerShell 5.1.26100) with Tenant running as SYSTEM.
//
// The statement is operators and a loop, and names no command, so nothing is
// looked up before it has run. It is a line of its own, so PowerShell's errors
// point into the script (from its line 2) and do not quote this one.
const psAbsoluteModules = `$env:PSModulePath=(@(foreach($d in $env:PSModulePath -split ';'){if($d -match '^([A-Za-z]:[\\/]|\\\\)'){$d}}) -join ';')+';'` + "\n"

// PowerShell returns script as Tenant runs it with `powershell -Command`: the
// same script after the statement that takes relative folders out of the
// module search path. What an operator approved is script; this is added
// where the process is started.
//
// ponytail: a script that opens with a `using` statement no longer parses,
// because `using` must come first. Hoist those statements over this one if a
// command that needs them turns up; writing the namespace out works today.
func PowerShell(script string) string { return psAbsoluteModules + script }
