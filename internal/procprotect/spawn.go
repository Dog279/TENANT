package procprotect

import "os/exec"

func Start(cmd *exec.Cmd) (err error) {
	Child(cmd)
	Ordinary(func() { err = cmd.Start() })
	return err
}

func Run(cmd *exec.Cmd) (err error) {
	Child(cmd)
	Ordinary(func() { err = cmd.Run() })
	return err
}

func Output(cmd *exec.Cmd) (out []byte, err error) {
	Child(cmd)
	Ordinary(func() { out, err = cmd.Output() })
	return out, err
}

func CombinedOutput(cmd *exec.Cmd) (out []byte, err error) {
	Child(cmd)
	Ordinary(func() { out, err = cmd.CombinedOutput() })
	return out, err
}
