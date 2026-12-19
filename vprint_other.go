//go:build !windows

package main

func virtualPrinterLoop()   {}
func vprintApply()          {}
func installedPrinterNames() []string { return nil }

func vprintPoke() {}
