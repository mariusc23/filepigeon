//go:build !unix

package main

func lockFile(string) (func(), error) { return func() {}, nil }
