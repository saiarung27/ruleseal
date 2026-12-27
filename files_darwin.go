package main

import "golang.org/x/sys/unix"

// exchange swaps two files in one step, so neither is ever missing.
func exchange(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
