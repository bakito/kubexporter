Output docs/vhs/progress-tui.gif
Require kubexporter
Set Shell bash
Set FontSize 16
Set Width 1400
Set Height 900
Set Padding 20
Set Framerate 12
Set PlaybackSpeed 1.5
Set TypingSpeed 40ms
Hide
Type "export PS1='$ '" Enter
Type "cd $(mktemp -d)" Enter
Type "clear" Enter
Show
Type "kubexporter --progress tui -w2 --archive" Enter
# the export is running: workers and the kinds being exported are followed
Sleep 20s
# the view stays open when the export is done: sort by size, filter and browse the kinds
Type "s" Sleep 500ms
Type "s" Sleep 500ms
Type "s" Sleep 2s
Type "/" Sleep 500ms
Type "apps" Sleep 500ms
Enter
Sleep 1s
Down Sleep 500ms
Down Sleep 2s
Type "?" Sleep 3s
Type "x" Sleep 500ms
# close the view, the result is printed to the terminal
Type "q"
Sleep 4s
