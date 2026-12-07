//go:build !windows || headless

package main

func prepareLaunch(args []string) ([]string, bool, error) { return args, false, nil }
func reportLaunchError(error)                             {}
