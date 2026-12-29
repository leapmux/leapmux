//go:build !linux && !darwin && !windows

package service

func readCheckoutMounts(string) (checkoutMounts, error) { return checkoutMounts{}, errCheckoutBoundary }
