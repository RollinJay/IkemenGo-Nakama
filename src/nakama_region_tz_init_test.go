package main

// Tests run with no time zone guess, whatever this machine's zone is;
// the region guess tests set serverDirectory.regionGuess.
func init() {
	regionGuessFunc = func() string { return "" }
}
