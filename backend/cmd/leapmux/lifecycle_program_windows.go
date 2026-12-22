package main

// onlyAccountChanges accepts each path on Windows. The account of the service is
// the account that runs this command, and the administrator helper registers a
// program only when it is the same file as its own.
func onlyAccountChanges(string) bool { return true }
