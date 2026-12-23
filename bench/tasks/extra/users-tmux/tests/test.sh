#!/bin/bash
ok=1; t(){ echo "== $1"; shift; "$@" && echo ok || { echo FAILED; ok=0; }; }
A(){ runuser -u agent -- "$@"; }
t "runs as agent" bash -c '[ "$(runuser -u agent -- id -un)" = agent ]'
t "agent cannot read root files" bash -c '! runuser -u agent -- cat /etc/shadow 2>/dev/null'
t "sudo back to root" bash -c '[ "$(su agent -c "sudo id -u")" = 0 ]'
A tmux new-session -x 160 -y 40 -d -s m 'bash --login'
A tmux send-keys -t m -- 'cd /app; tty; stty size; echo $((6*7)) > out; seq 1500; tmux wait -S done' Enter
t "tmux wait" runuser -u agent -- timeout 20s tmux wait done
t "scrollback" bash -c '[ "$(runuser -u agent -- tmux capture-pane -p -S - -t m | grep -c "^[0-9]*$")" -ge 1500 ]'
A tmux send-keys -t m -- 'clear; stty size; sleep 100' Enter; sleep 1; A tmux resize-window -t m -x 100 -y 30; sleep .5
A tmux send-keys -t m C-c; sleep .5; A tmux send-keys -t m 'echo rc-$?; stty size' Enter; sleep 1
t "ctrl-c and resize" bash -c 'p=$(runuser -u agent -- tmux capture-pane -p -t m); grep -q "^rc-130" <<<"$p" && grep -q "^30 100" <<<"$p"'
A tmux send-keys -t m -- 'asciinema rec -q -c "echo rec" /tmp/r.cast; tmux wait -S rec' Enter
t "asciinema" bash -c 'runuser -u agent -- timeout 20s tmux wait rec; grep -q rec /tmp/r.cast'
nohup setsid sleep 1000 >/dev/null 2>&1 &
t "nohup survives its command" bash -c 'sleep 1; pgrep -f "sleep 1000"'
echo $ok > /logs/verifier/reward.txt
