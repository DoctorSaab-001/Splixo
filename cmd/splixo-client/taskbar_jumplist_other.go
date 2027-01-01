//go:build !windows

package main

//nolint:unused
func setSplixoAppUserModelID() error {
	return nil
}

//nolint:unused
func setPinnedTaskbarShortcutAppID() error {
	return nil
}

//nolint:unused
func startTaskbarJumpList(interface{}) {}
//nolint:unused
func refreshTaskbarJumpList(bool)      {}
//nolint:unused
func setDesktopWindowIcon() error      { return nil }
