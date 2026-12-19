//go:build !unix

package fsperm

func repairPath(string) (bool, error) { return false, nil }

func repairTree(string) (int, error) { return 0, nil }
