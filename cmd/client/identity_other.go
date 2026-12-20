//go:build !linux

package main

import "os"

func fileIdentity(os.FileInfo) string { return "" }
