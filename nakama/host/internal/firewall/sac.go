package firewall

// SACState is Windows' Smart App Control state (spec §4.8).
type SACState string

const (
	SACOff        SACState = "off"
	SACOn         SACState = "on"
	SACEvaluation SACState = "evaluation"
	// SACNotPresent: this Windows has no Smart App Control, or this is not Windows.
	SACNotPresent SACState = "not_present"
	// SACUnknown: the state could not be read (or test mode).
	SACUnknown SACState = "unknown"
)

// sacFromValue maps VerifiedAndReputablePolicyState (HKLM\SYSTEM\CurrentControlSet\Control\CI\
// Policy, readable without admin): 0 off, 1 on, 2 evaluation.
func sacFromValue(v uint64, found bool) SACState {
	if !found {
		return SACNotPresent
	}
	switch v {
	case 0:
		return SACOff
	case 1:
		return SACOn
	case 2:
		return SACEvaluation
	}
	return SACUnknown
}

// SmartAppControl reads the Smart App Control state. Outside Windows it is SACNotPresent; in
// test mode, without IKEMEN_HOST_TEST_OS_READERS=1, it is SACUnknown and nothing is read.
func SmartAppControl() (SACState, error) {
	if !realReadersAllowed() {
		return SACUnknown, nil
	}
	return readSAC()
}

// Advice is the text step 1 of the wizard shows; empty when nothing needs saying.
func (s SACState) Advice() string {
	switch s {
	case SACOn:
		return "Smart App Control is on. It blocks unsigned programs with no way to allow them, which likely includes Nakama and PostgreSQL, " +
			"so the server cannot run on this PC unless Smart App Control is turned off in Windows Security > App & browser control " +
			"(it can't be turned back on without reinstalling Windows). Or use a rented server (VPS)."
	case SACEvaluation:
		return "Smart App Control is in evaluation mode. Windows may turn it on later, and then it would block the server's programs. " +
			"To avoid that, turn it off in Windows Security > App & browser control, or use a rented server (VPS)."
	}
	return ""
}
