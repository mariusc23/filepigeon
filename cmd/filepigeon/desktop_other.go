//go:build desktop && !darwin

package main

func showInAppSwitcher(bool) {}

func enableTrayDrop() bool { return true }

func registerServices() {}
