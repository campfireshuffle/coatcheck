package config

const (
	workID   = "01900000-0000-7000-8000-00000000a001"
	homeID   = "01900000-0000-7000-8000-00000000a002"
	serverID = "01900000-0000-7000-8000-00000000b001"
	otherID  = "01900000-0000-7000-8000-00000000b002"
)

// fixture prefixes servers with an empty work and home profile.
func fixture(servers string) string {
	return "[[profiles]]\nid = '" + workID + "'\nname = 'work'\n" +
		"[[profiles]]\nid = '" + homeID + "'\nname = 'home'\n" + servers
}
