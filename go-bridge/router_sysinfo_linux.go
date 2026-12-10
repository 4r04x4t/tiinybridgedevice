//go:build linux

package main

import "syscall"

// readUname asks the kernel for the fields of `uname -a` without a fork.
func readUname() (unameFields, error) {
	var u syscall.Utsname
	if err := syscall.Uname(&u); err != nil {
		return unameFields{}, err
	}
	return unameFields{
		Sysname:  utsString(u.Sysname[:]),
		Nodename: utsString(u.Nodename[:]),
		Release:  utsString(u.Release[:]),
		Version:  utsString(u.Version[:]),
		Machine:  utsString(u.Machine[:]),
	}, nil
}

// utsString turns a NUL-padded Utsname field into a string. The element type
// is int8 on most Linux ports and uint8 on arm, so it is generic.
func utsString[T int8 | uint8](field []T) string {
	buf := make([]byte, 0, len(field))
	for _, c := range field {
		if c == 0 {
			break
		}
		buf = append(buf, byte(c))
	}
	return string(buf)
}
