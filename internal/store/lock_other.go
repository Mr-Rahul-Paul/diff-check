//go:build !unix

package store

func lockFile(string) (unlock func()) { return func() {} }
