package transport

// Profile is an SSH profile: it decides whether the SSH configuration of
// the operator and of the system takes part in a connection.
type Profile int

// The SSH profiles. The zero value is no profile.
const (
	// ProfileOperator reads the SSH configuration of the operator and of
	// the system after the enforced options and the values of the project.
	ProfileOperator Profile = iota + 1
	// ProfileIsolated reads no configuration other than the generated file.
	ProfileIsolated
)

// The names of the profiles, as the option --ssh-profile and the variable
// STARSHIFT_SSH_PROFILE spell them.
const (
	profileOperatorName = "operator"
	profileIsolatedName = "isolated"
)

// ProfileNames returns the accepted names of the profiles, the default
// first.
func ProfileNames() []string {
	return []string{profileOperatorName, profileIsolatedName}
}

// ParseProfile returns the profile with the given name. It reports false
// for every other text: names are not abbreviated and have one spelling.
func ParseProfile(name string) (Profile, bool) {
	switch name {
	case profileOperatorName:
		return ProfileOperator, true
	case profileIsolatedName:
		return ProfileIsolated, true
	default:
		return 0, false
	}
}

// String returns the name of the profile.
func (p Profile) String() string {
	switch p {
	case ProfileOperator:
		return profileOperatorName
	case ProfileIsolated:
		return profileIsolatedName
	default:
		return "unknown"
	}
}

func (p Profile) valid() bool {
	return p == ProfileOperator || p == ProfileIsolated
}
