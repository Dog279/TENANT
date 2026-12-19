package procprotect

const psAbsoluteModules = `$env:PSModulePath=(@(foreach($d in $env:PSModulePath -split ';'){if($d -match '^([A-Za-z]:[\\/]|\\\\)'){$d}}) -join ';')+';'` + "\n"

func PowerShell(script string) string { return psAbsoluteModules + script }
