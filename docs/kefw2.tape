# VHS 2 renders the terminal directly; no browser or Music.app is needed.
# Run with task docs:record to build and use a backed-up, isolated config.
Output kefw2.gif
Output kefw2.mp4
Set Shell bash
Set FontSize 16
Set Columns 88
Set Rows 56
Set Padding 20
Set WindowBar Colorful
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms
Set Framerate 15
Set CursorBlink false
Env PS1 "demo> "
Env COLORTERM "truecolor"
Require kefw2
Require copilot

Hide
Type@0ms `unset PROMPT_COMMAND; PS1='demo> '; kefw2() { command kefw2 --config "$KEFW2_DEMO_CONFIG" "$@"; }; ORIGINAL_VOLUME=$(kefw2 volume --json | sed -E 's/.*"volume":([0-9]+).*/\1/')`
Enter
# Feed the CLI's actual completion candidates to Bash without re-parsing the command line.
Type@0ms '_demo_kefw2_complete() {'
Enter
Type@0ms `local prefix="${COMP_WORDS[COMP_CWORD]}" choices choice`
Enter
Type@0ms `COMPREPLY=(); choices=$(kefw2 __completeNoDesc "${COMP_WORDS[@]:1:COMP_CWORD-1}" "$prefix" 2>/dev/null) || return`
Enter
Type@0ms `while IFS= read -r choice; do case "$choice" in ""|:*) ;; "$prefix"*) COMPREPLY+=("$choice");; esac; done <<< "$choices"`
Enter
Type@0ms '}'
Enter
# Run from the isolated demo home so Copilot cannot discover kefw2 from this repository.
Type@0ms 'complete -F _demo_kefw2_complete kefw2; cd ~; clear'
Enter
Wait+Line@30s /demo>/
Show

# Discover speakers and select the default.
Type "# KEF speakers, straight from your terminal"
Enter
Type "kefw2 --help"
Enter
Wait+Line@30s /demo>/
Sleep 3s
Ctrl+L
Type "# Discover speakers, save them, and choose the one to control"
Enter
Type "kefw2 config speaker discover --save"
Enter
Wait+Line@30s /demo>/
Type "kefw2 config speaker list"
Enter
Wait+Line@30s /demo>/
Type 'kefw2 config speaker default "HillisDesk"'
Enter
Wait+Line@30s /demo>/
Sleep 2s

# Complete a volume preset, then restore the original value.
Ctrl+L
Type "# Use Tab twice to see volume presets"
Enter
Type "kefw2 vol "
Tab@400ms 2
Wait+Screen@10s /100/
Sleep 2s
Type "3"
Tab
Wait+Screen@10s /demo> kefw2 vol 30/
Sleep 1s
Enter
Wait+Line@30s /demo>/
Type "kefw2 vol"
Enter
Wait+Screen@10s /Volume is: 30%/
Sleep 2s
Hide
Type@0ms `kefw2 volume "$ORIGINAL_VOLUME"; clear`
Enter
Wait+Line@30s /demo>/
Show

# Find and play a station, then save it as a favorite.
Ctrl+L
Type "# Find a station and add it to favorites"
Enter
Type 'kefw2 radio search "BBC Radio 6 Music"'
Enter
Wait+Screen@30s /BBC Radio 6 Music/
Sleep 2s
Enter
Wait+Line@30s /demo>/
Type 'kefw2 radio popular --save-favorite "BBC Radio 6 Music"'
Enter
Wait+Line@30s /demo>/
Wait+Screen@30s /Saved to favorites: BBC Radio 6 Music/
Sleep 2s
Ctrl+L
Type "# Use Tab twice to see saved stations"
Enter
Type "kefw2 radio favorites "
Tab@400ms 2
Wait+Screen@30s /BBC Radio 6 Music/
Sleep 3s
Ctrl+C
Wait+Line@30s /demo>/

# Show the current speaker state before queueing podcasts.
Ctrl+L
Type "kefw2 status"
Enter
Wait+Line@30s /demo>/
Sleep 3s

# Build a mixed podcast queue using the interactive browser.
Ctrl+L
Type "# Podcasts: browse episodes, then add them to the queue"
Enter
Type "kefw2 queue clear"
Enter
Wait+Line@30s /demo>/
Type 'kefw2 podcast search --queue "Techtopia"'
Enter
Wait+Screen@30s /TechTopia/
Type "TechTopia"
Sleep 1s
Enter
Wait+Screen@30s /Episodes/
Sleep 1s
Enter
Wait+Screen@30s /Techtopia Update/
Sleep 3s
Ctrl+A
Wait+Screen@30s /Added to queue:/
Down
Ctrl+A
Sleep 2s
Escape
Wait+Line@30s /demo>/
Type 'kefw2 podcast search --queue "99% Invisible"'
Enter
Wait+Screen@30s /Search results for '99% Invisible'/
Type "99% Invisible"
Sleep 1s
Enter
Wait+Screen@30s /Episodes/
Sleep 1s
Enter
Wait+Screen@30s /100 Objects|Are They Dead Yet/
Sleep 3s
Enter
Wait+Line@30s /demo>/

# Queue management, saving and playback. Saved podcast queues on main lose
# Airable playback context, so play the live queue without reloading it.
Ctrl+L
Type "kefw2 queue list"
Enter
Wait+Line@30s /demo>/
Sleep 4s
Type 'kefw2 queue save "demo-podcasts"'
Enter
Wait+Line@30s /demo>/
Type "kefw2 queue saved"
Enter
Wait+Line@30s /demo>/
Sleep 2s
Type "kefw2 queue play 3"
Enter
Wait+Line@30s /demo>/
Sleep 3s
Type "kefw2 pause"
Enter
Wait+Line@30s /demo>/
Sleep 3s
Type "kefw2 play"
Enter
Wait+Line@30s /demo>/
Sleep 3s
Type "kefw2 queue"
Enter
Wait+Screen@30s /Play Queue/
Sleep 3s
Up
Sleep 1s
Escape
Wait+Line@30s /demo>/

# Use the original full-size, colored ASCII renderer for the artwork scene.
Ctrl+L
Type "# Full-size, colored ASCII cover art"
Enter
Type "kefw2 status --ascii"
Enter
Wait+Line@30s /demo>/
Wait+Screen@30s /100 Objects|Johnny Appleseed/
Sleep 5s

# Keep live watch focused on metadata and playback controls.
Ctrl+L
Type "# Live status and keyboard controls"
Enter
Type "kefw2 status watch --minimal"
Enter
Wait+Screen@30s /99% Invisible|100 Objects|Johnny Appleseed/
Sleep 5s
Right
Sleep 2s
Space
Sleep 2s
Space
Sleep 2s
Type "q"
Wait+Line@30s /demo>/
Ctrl+L
Type "kefw2 status --json"
Enter
Wait+Line@30s /demo>/
Sleep 4s
Type "kefw2 pause"
Enter
Wait+Line@30s /demo>/
Sleep 2s

# Install the bundled agent skill, then let Copilot CLI drive the speakers.
Ctrl+L
Type "# Teach your AI agent to use kefw2"
Enter
Type "kefw2 skill setup -v"
Enter
Wait+Line@30s /demo>/
Sleep 3s
Ctrl+L
Type `copilot -p "Play DR P3 radio on my speakers" --yolo`
Enter
Wait+Line@240s /demo>/
Sleep 4s
Ctrl+L
Type "kefw2 status"
Enter
Wait+Line@30s /demo>/
Sleep 5s
