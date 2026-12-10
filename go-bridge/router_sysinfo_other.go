//go:build !linux

package main

import "errors"

// readUname has no uname system call outside Linux; GET /router/info then
// falls back to the uname program for this one field.
func readUname() (unameFields, error) {
	return unameFields{}, errors.New("uname: not available on this platform")
}
