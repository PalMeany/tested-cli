//go:build !linux && !darwin

package ui

func termWidth() int { return 100 }
