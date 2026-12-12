//go:build !unix

package main

// watchResize does nothing where the console sends no resize signal; the
// terminal keeps the size it was attached with.
func watchResize(int, func(int, int) error) (stop func()) { return func() {} }
