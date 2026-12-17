package slashcmd

// disabled lists the (command, channel) pairs that are switched off. Every
// pair absent from this table is enabled, so a new channel gets every command
// and a new command reaches every channel by default.
//
// This table is policy only. Whether a session can actually run a command
// (for example /init needs an L2 session with a project directory) is decided
// by the Target at run time and reported to the user.
var disabled = map[string]map[Channel]bool{
	// The Web Console has no channel user ID to report.
	"myid": {ChannelWeb: true},
}

// Enabled reports whether command (canonical name, no slash) is enabled on ch.
func Enabled(command string, ch Channel) bool {
	return !disabled[command][ch]
}
