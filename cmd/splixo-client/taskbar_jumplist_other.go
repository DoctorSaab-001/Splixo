//go:build !windows

package main

func setSplixoAppUserModelID() error {
	return nil
}

func setPinnedTaskbarShortcutAppID() error {
	return nil
}

func startTaskbarJumpList(interface{}) {}
func refreshTaskbarJumpList(bool)      {}
func setDesktopWindowIcon() error      { return nil }
