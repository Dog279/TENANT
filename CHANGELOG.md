# Changelog

Notable changes to Tenant. Releases are tagged `vX.Y.Z`; their binaries are on the
Releases page.

## Unreleased

- **Going back to an older version loses the new settings.** A version without the settings listed below rewrites
  `config.json` without them the first time it saves: each scheduled job's Improvement and Data, and under `improve`
  the two switches, `at_once`, `time_limit`, `approval`, `jobs_every`, `loop_every`, `grade_every`,
  `candidate_every`, `intake_*` and `work_checks`; and the `scope` of a model provider and of `embed`.
  Keep a copy of the file before you go back, or set them again afterwards.
- **A scheduled job whose step was refused is recorded as failed.** When the sandbox refused a command of a job that
  asks your agent, or the job tried the screen tools without Use the computer, the run was recorded as ok and the
  card said `last ok`; only the agent's answer said otherwise. Such a run now fails, as a shell job's already did:
  the card and the history show the error, the notification says the job failed, and `cron/1001` ends with
  `opcode=fail`. The agent's answer is kept as the run's summary, and an agent that started the run with
  `cron_run_now` gets it after the error. Not counted: a refused command that still exited 0, a command refused in
  the background or inside `os_python`, and a step refused inside a sub-agent the job started.
- **The `sandbox-unattended` alert fires.** The built-in rule filtered on `data.surface`, where the surface is never
  stored, so a sandbox refusal in a scheduled job raised no alert in any version. The rule now reads `surface`. A
  rule of your own that copied the old filter needs the same change.
- **A data folder whose path holds `#`, `?` or `%` keeps its databases where they belong.** Tenant handed SQLite
  each database's path unescaped, and SQLite cut it at `#` or `?`: the database was written to a file named by the
  path up to that character, outside the data folder. Every database path is now escaped. An install with such a
  path starts with empty databases at the real paths; its earlier data is still in that other file.
- **A scheduled job writes its whole answer out.** A job was offered `ui_render`, the tool that draws a table, steps,
  choices or a form on screen, though nobody is there to see it. What it drew was lost: the job's history, its
  notification and improvement got only the sentence after it. A job is no longer offered that tool.
- **Security: improvement never changes a job that makes changes, or has a power only you give, by itself.** A
  suggestion for such a job waits for you whatever its setting, Allow is greyed out for it, and a change
  improvement makes to your agent does not reach it: it keeps a copy of what it had.
- **Security: the API key alone no longer decides what improvement makes live.** Apply, Revert, Keep, Apply to
  the agent, accepting a check, the Quality and Improvement switches and the limits on the Quality page need a
  signed-in browser; a script gets 403 and a Security record.
- **Security: a self-hosted model counts as internal only at an address of your own.** For vLLM, Ollama, llama.cpp
  and OpenAI-compatible servers the kind alone does not make a model internal: the endpoint must be this
  machine, a private or tailnet address, a name without a dot, or one ending in `.local`, `.lan`, `.internal`,
  `.home.arpa` or `.ts.net`. **On upgrade**, mark your own server at a public name with `"scope": "internal"` in
  `config.json`, or a sub-agent on it asks before it is handed what its parent read.
- **Security: a work check's run cannot open your real data, config or log folder** with its file tools, nor with
  commands in a sandbox that enforces. On the `host` backend a command that names one is refused, but nothing confines it.
  What `--os-deny-roots` names is now closed to sandboxed commands everywhere.
- **Security: the agent's file tools cannot open `<data>/eval-artifacts`** (improvement's records and the check
  reports) **or write the scheduled jobs' history.**
- **An internal job's runs stay inside in two more ways.** The job is skipped when the embedder is external, and a
  chat turn that ran the job is not graded, or made into a check, by an external model.
- **Runs a webhook started are not read by improvement**, neither for a suggestion nor to judge a change.
- **A change to a scheduled job is watched, and taken back when it does not prove itself.** Once the job
  has three runs after the change, they are compared with three from before it: the answers, blind, and
  failures, time and tokens. Better answers at no more than 1.5 times the time and tokens are kept, and so is
  the same quality at a fifth less, when that is at least 2 seconds or 200 tokens. Anything else is reverted by itself, or waits for Revert or Keep when
  `improve.approval` is `"ask"`. The job's row shows how far it is. An internal job's answers never go to an
  external model; time, tokens and failures then decide. Runs that Tenant or an unreachable model cut short do
  not count, and editing the job's prompt closes the watch, or a suggestion that waits, without a verdict.
- **A change that was kept for one job can be applied to your agent as a whole**, from the Quality page or
  with `tenant improve loop widen`. Jobs that are Off stay as they are.
- **A scheduled job that does what was asked is left alone.** Its runs are read for real weaknesses only,
  and when there are none nothing is suggested.
- **Improvement suggests changes for one scheduled job.** Once a day (`improve.jobs_every` sets another
  pace, or `"off"`), a model reads the last runs of each job whose Improvement is Ask or Allow,
  once it has three new ones, and suggests a change to that job's standing instructions and skills. No
  job is run for it. In Ask the suggestion waits for you: the job's row says so, and Apply and Dismiss
  are on the Quality page and in `tenant improve loop`. In Allow it goes live by itself, unless
  `improve.approval` is `"ask"`. It applies to that job only, which keeps following your agent in
  everything else.
- **A scheduled job's data is Internal or External.** Internal is the default: improvement never gives
  the job's runs to an external model, and the job's row says when it is skipped for that. Set it in the
  job's row or with `/cron job <id> data internal|external`.
- **The cron history keeps the last three runs of every job** when it is shortened, not only the last one.
- **Improvement is set for each scheduled job: Off, Ask or Allow.** Off is the default and freezes
  the job: when improvement changes your agent's standing instructions or skills, the job keeps the
  ones it had. The job's row on the Scheduled jobs page then shows "Own setup", with Reset to make it
  follow the agent again. What you change by hand (standing instructions, also in the soul file, and
  skills) still reaches every job. A job in Ask or Allow follows the agent, as every job did before; a frozen job switched to one of them
  does so from that moment, and keeps only a change that was made for it alone.
  Set it in the job's row or with `/cron job <id> improve off|ask|allow`.
  A job that runs a command has no such setting. **On upgrade every existing job is Off.**
- **Every run of a scheduled job starts with a clean conversation.** Prompt jobs shared one
  conversation (those that may make changes shared a second one), so what one job was asked and
  answered was still in view when the next one ran; only a run with a webhook's payload started
  clean. Now no run sees an earlier one, of the same job or another. What a job should have
  next time still goes in memory, a file or its own prompt.
- **Scheduled jobs: one job at a time can use the computer, leave the sandbox, or start outside
  it.** Leave the sandbox and Use the computer stay denied for every scheduled job by default,
  and the defaults cannot allow them. You can now allow either for one job: in the job's Edit
  popup on the Scheduled jobs page, or with `/cron job <id> set sandbox|computer allow` in the
  terminal app. With Leave the sandbox, a command of that job that the sandbox stops is run
  again the way your OK would run it, with nobody asked: outside the sandbox, or with the
  `container` backend in a new container that has the one thing it needed. Background commands
  and `os_python` have no second run. With Use the computer, that job's tasks get the screen
  tools without asking: only while computer use is switched on, only on the computer running
  Tenant, and only for a job that makes changes. A job that runs one command never has the
  screen. A job can also be set to start outside the sandbox (Starts, in the same popup, or
  `/cron job <id> starts outside`): every command it runs then uses the host from the first
  one, while every other job stays in the sandbox. Out there a command can read and change
  whatever your account can, Tenant's own settings included. None of the three is a setting
  for a job that runs on a fleet machine, and none reaches a fleet machine from a job here.
  **Only you give them, and only to the job you were looking at:** a change in the popup that
  gives a job more is refused if the job changed after you opened it. Your agent's own job
  tools cannot set them, cannot change or turn on a job that has one, and can run such a job
  only from a conversation you started, after a request that is approved each time. A script
  with the dashboard's API key alone cannot give one either, and cannot start or turn on a job
  that has one; the webhook route never starts such a job. The key still answers a waiting
  approval, as before, that request of your agent's included; a script cannot make your agent
  ask. A job with one runs in a conversation of its own, emptied before each run, so nothing
  another job read is in front of it. The job's card, `/cron` and `tenant security audit` name
  every job that has one, and the record of each run that runs commands says where they were set
  to start (`starts`, on `cron/1001`). A sub-agent that such a job starts has what the job has.
  The proven rule for the screen tools now reads: your own task at this computer, or a scheduled
  job whose own setting allows it; never a script, and never any other surface (TEN-759,
  TEN-760).
- **Security: a task in the sandbox cannot use a background process that runs outside it.** A
  task whose own commands run in the sandbox can no longer list, read, write to, stop or wait
  on a background process that another conversation started outside the sandbox, nor read its
  log file; the refusal is in the Security log (`security/4202`). Before, any task could write
  to any background process, so a sandboxed job could type a command into a shell that a job
  or a chat had left running outside. The conversation that started a process keeps it, and a
  task that runs on the host keeps today's reach (TEN-760).
- **Security: the API key alone no longer turns on "Scheduled jobs may make changes".** Turning
  that switch on needs a signed-in browser or the terminal app; turning it off stays open to
  the key. Every route that changes what a job may do now answers a script with 403 and a
  Security record before any confirm step (it could answer 428 without a record before)
  (TEN-759, TEN-761).
- **Scheduled jobs: a place to write the job, and to change it later.** Add a job now starts
  with What it does and, under it, a box for the job itself: several lines of instructions for
  your agent, or one line for a command. A job's Edit popup (the button was Permissions) shows
  its text, schedule, time zone and name and saves a change in place; the job keeps its id,
  its history and its settings. Saving a job that runs a command or makes changes asks you
  first, and a save is refused if the job changed after you opened the popup. In the terminal
  app: `/cron job <id> prompt <text or command>`, `schedule <sched>`, `tz <zone>|default` and
  `name <text>|none`. A job's text is now held to 8,192 bytes (its name and schedule to 200,
  its time zone to 64) on the page and in the terminal app too, as it already was for your
  agent's tools (TEN-761).
- **Run limits can be changed on the Sub-agents page.** Each row of the Run limits card has an
  Edit that saves that one key of `budgets` in `config.json`; an empty value or 0 turns a
  limit off (for Sub-agents at once, Browsers at once and Message history kept it means the
  default). A change applies from the next run, in `tenant serve` and in the terminal app,
  with no restart; a run that is going keeps the limits it started with. A running Tenant now
  reads the limits from `config.json` when a run begins, so a change made by hand applies the
  same way; if the file goes missing or cannot be read, the last limits stay, and a limit
  cannot be saved from the page while there is no `config.json`. A `max_concurrent_subagents`
  above 4, which never took effect, now does. The cost rates are two rows, one for each key
  (TEN-762).
- **Conversations are named for what they covered.** After an answer in Chat or the terminal
  app, your agent asks its model for a short title for the conversation, and again after ten
  more messages; the Conversations list shows it in place of the first message. A name you
  give with Rename always wins. The request goes only to the model that just answered, after
  the answer, with 30 seconds and no fallback to another model; the next task, Clear, or
  opening another conversation cancels it. A reply that was cut off, or that is the model's
  thinking rather than its answer, gives no title, and after an attempt that gave none the
  conversation is not asked again for ten messages. Scheduled jobs, chat relays, sub-agents,
  evals and the `echo` backend never ask for a title. `"conversation_titles": false` in
  `config.json` turns the titles off, without a restart: a title is an extra prompt, which can
  push the conversation out of a self-hosted server's only prompt cache. `tenant privacy`
  removes a title written after a line it deletes in the same month's file (TEN-763).
- **The Conversations list shows what continuing would send.** "about 89K tokens to continue"
  is the next request if you opened the conversation and went on: the prompt, tools and memory
  that every message sends, plus the history as it is put back. It is the provider's own count
  where one was recorded (`prompt_tokens`, on the assistant's line in the archive from this
  version on) plus the text since, and an estimate otherwise. Before, it was the archive's
  bytes divided by four (TEN-764).
- **Token counts read in K, M, B and T.** 1,383,380,000 tokens is `1.38B`, not `1383.38M`.
  From a million up a count has three figures at most (`12.3M`, `123M`). The terminal app
  uses the same rule, with a capital K (TEN-765).
- **The Overview's range switches in place.** Choosing 1 day, 7 days or 30 days slides the
  highlight to it and draws only the figures again; the page does not reload. The address
  keeps the range, arrow keys move between the options, and with scripts off a Show button
  does the same (TEN-766).
- **One gap between cards on every dashboard page.** Cards sat anywhere from 0 to 30 pixels
  apart (on the Overview, What it may do touched Quality). Every pair is now 16 pixels apart,
  down and across, at desktop and phone width. Chat messages are 16 pixels apart too (they
  were 12), and so are the two columns of a two-column page (they were 30) (TEN-767).
- **On macOS, `git` and `gh` use your logins in the sandbox without asking.** A command made
  only of `git` and `gh` calls (`cd <folder>` may stand between them) can use the ssh agent
  and read `~/.ssh/config`, `config.d`, `known_hosts`, `known_hosts2` and `*.pub`,
  `~/.git-credentials`, and gh's `hosts.yml` and `config.yml` when gh keeps its login in a file. Scheduled jobs too. It applies only to what
  is on a list: the git commands that reach a remote (`push`, `fetch`, `pull`, `clone`,
  `ls-remote`, `submodule update`), with everyday local ones beside them (`add`, `commit`,
  `merge` and the like), gh's everyday ones, and for each of them the options known not to name
  a program, write a file the text names or read one outside the repository. Any other command
  or option, `git lfs` and `gh release download` among them, runs in the sandbox without the
  logins, as before. Private key files stay closed, and so does the keychain. **Still asks:** a
  login in the keychain, which is where
  both Apple's git and `gh auth login` keep it. For GitHub, `gh auth login
  --insecure-storage` and then `gh auth setup-git` make both work; the token is then in a
  file your other programs can read. Also a key that is not in the agent (`ssh-add` it), and
  a command with anything else in it: a pipe (`gh pr list | head`), a wildcard, a variable, or a
  quoted text with a space or a sign, except where a message, a title or a body belongs:
  `git commit -m "fix: two words" && git push` and `gh pr create --title "Add it" --body "Closes
  #12."` get the logins. Such a text is quoted as a whole and stands apart from its option (not
  `--title="Add it"`), and in double quotes it holds no `$`, backtick or
  backslash. `2>&1` may end a call. A `gh` call that is told to go to an `http://` address (`gh api
  http://...`, `-R http://...`) asks too, because gh would send its token there unencrypted; a title, a
  body or a comment that is such a link does not. **The price:** whatever git
  or gh run from the repository or its remote has the same reach, not only what an earlier
  command wrote. A hook, a filter or a setting in a repository, one that the same command just
  cloned included, can log in as you to any host that accepts your keys, sign with them, and can read gh's login and
  `~/.git-credentials` and send them away. It stays in the sandbox otherwise. A process that a
  hook leaves behind keeps this reach until it ends, also after `git_logins` is turned off, and
  can pass the agent on to other commands. To turn it off:
  `"exec_profiles": {"default": {"git_logins": false}}`; a running Tenant reads it within
  seconds. A profile with `"enforce": true` or a named backend does not have it. When
  `SSH_AUTH_SOCK` is a symbolic link, it is followed to the socket, unless the link, or one on the
  way, is in a folder commands may write: then git and gh do not get the agent. **New in every
  `restricted` profile on a Mac, those with `"enforce": true` or a named backend and a fleet
  machine's included:** a failed ssh login of `git` and a failed signature now count as refused by
  the sandbox, also when the cause is the remote (a wrong address, a host that is down). A chat
  asks to run the command outside, a scheduled job reports a refusal, which the
  `sandbox-unattended` alert matches, and a dry run runs the command a second time, on the host. No sandboxed
  command can connect to this Mac's own ssh port, 22, any more, and no other command of the
  built-in profile can connect to the ssh agent that Tenant was started with: before, one that found
  its socket could. `"env_pass": ["SSH_AUTH_SOCK"]` on a surface gives it to all of them; an
  `env_set` that names another agent does not. `tenant sandbox run --backend container` no longer
  mounts Desktop, Documents, Downloads and the temp folders, as a profile that names `container`
  does not (TEN-748).
- **Security: on macOS, commands run in an enforcing sandbox by default.** Every command the
  agent runs on the Mac Tenant runs on, scheduled jobs included, can now write only to
  Desktop, Documents, Downloads and the temp folders, and cannot read Tenant's own folders,
  the credential stores or any other file the file tools call secret. **A fleet machine is
  not covered:** its commands, and the jobs placed on it, follow the `--sandbox` it was
  installed with, `host` by default, which confines nothing. To change it, set the `sandbox`
  key of the machine's `child.json` to `restricted` (it is read again at every call), or
  `tenant child uninstall` on the machine and enroll it again with `tenant child install
  --sandbox restricted`. Before, interactive commands ran without a sandbox and scheduled
  jobs in a dry run that blocked nothing. When the sandbox stops a command, Tenant asks whether to run
  it outside; **always** saves the one folder. A scheduled job has nobody to ask, so it
  fails and raises an alert. These fail without a request too: a background command,
  `os_python`, and every command of `tenant os`, `mcp-memory --tools`, `orchestrate`,
  `research` and the evals, which have nobody to ask. **A command still running at its
  timeout is now ended**, not moved to the background: that is 120 seconds unless the call
  says more, and 600 at most, so a long build or install has to be started in the
  background. **Check these after the update:** `git` and `gh` with
  a login in the keychain, and tools that keep one in a credential store (`aws`, `kubectl`,
  `docker`), ask each time, and fail in a scheduled job; a scheduled job that writes elsewhere needs its
  folder in `write_roots`. A setup with `"enforce": true` keeps its stricter profile: remove
  the key to get this one. The same longer list applies to the `container` backend and to
  local MCP servers: a container folder that holds a listed file is refused. Copying a
  folder with `clonefile` no longer opens a denied file in it, for MCP servers too. A folder
  a command may write to, or works in, must be a real folder: when it is a symbolic link, or
  is reached through one, the command does not run and the error names the link. **Check**
  `write_roots`, `mcp_servers` work and write folders, and a Desktop, Documents or Downloads
  you replaced by a link. **When the sandbox itself cannot start, commands do not move to
  the host:** each one asks to run outside it, with the reason, and a scheduled job, a
  background command or `os_python` fails. Tenant tries the sandbox again at the next
  command, and the startup lines of the terminal app and `tenant serve`, `tenant doctor`,
  `tenant security audit`, `tenant sandbox probe` and the dashboard's safety page say that
  it is down. A command cannot change the mode, owner or access list of a folder it may
  write to, or delete that folder, and it cannot open a terminal, neither to read what is
  typed nor to write to the screen, and it cannot reach a `screen` or tmux session in the
  usual folders. **While the network is open, a sandboxed command can reach whatever listens
  on this computer without a login** (a development server, a database, another program's
  control port or socket, a terminal multiplexer other than those two), and through such a
  program it can do what that program can. The sandbox closes Tenant's own files and
  browser, the credential stores, the ssh agent (but not to git and gh, above), `screen` and
  tmux sockets and the
  container engine sockets it knows; `"network": "none"` for a surface closes the rest, at
  the cost of every command that needs the network. The network stays on by default.
  `tenant sandbox probe`, `tenant doctor` and `tenant security audit`
  (`execution.network-on`, a note that changes no count and no exit code) name the surfaces
  whose enforcing sandbox has it on by default (not one set to `full`; the audit only while the
  agent can run commands) and give the settings line that turns it off, for one that does not
  need it. The probe's NET POLICY column shows every surface.
  **A sandboxed command can also read the
  starting environment and arguments of your other processes**, which no macOS sandbox rule
  stops: the 1Password service account token while `op` runs, the `env_set` and `env_pass`
  values of a local MCP server, and a key Tenant was started with. For 1Password
  prefer the `connect` or `desktop` sign-in, which give `op` no token (`service_account` and
  `desktop_setup` both put one in its environment), and for an MCP server a key file in its
  work folder in the data folder. On macOS Tenant's browser now keeps its profile in `browser/` in the data folder and is controlled on a port from 47700 to 47763,
  which commands cannot connect to, through Tenant's web proxy either, whatever
  `--web-private-network` allows; put a server of your own on another port. Commands and the
  file tools cannot replace the binary an update tries out or the previous one kept beside it.
  Pictures of the screen and pasted pictures no longer go through the temp folder. `rsync -a` into Documents
  itself copies the files and then fails: copy into a subfolder, or use `rsync -rlt`. The
  card that asks to leave the sandbox always says that the command then has no file and no
  network boundary. With the claude CLI as the model, the files of a call (system prompt,
  pictures) are in `claude/` in the data folder, which commands cannot read, and no longer
  in the temp folder. To turn the sandbox off, set
  `"exec_profiles": {"default": {"backend": "host"}}` in `settings.<agent>.json`. The
  terminal app and `tenant serve` read it within seconds, and a Python runner that is
  already open is ended at its next call; other commands, such as `tenant mcp-memory`, read
  it when they start. **On every system**, `tenant mcp-memory --tools`, `orchestrate`,
  `research` and the evals ignored `exec_profiles` before and now follow it: where a profile
  names `container`, their commands run there, or do not run without Docker. A surface with
  an entry of its own needs it there too. On Linux and Windows commands still run without a
  sandbox unless a profile names `container`; the startup lines of the terminal app and
  `tenant serve`, `tenant doctor` and `tenant sandbox probe` say so. `tenant security audit`
  reports `permissions.host-exec-allow` as critical when `exec` is on Allow and any surface
  runs on the host, not only the terminal's, and names the surfaces; the dashboard's safety
  page names them too (TEN-748).
- **The agent uses a fleet machine only when the task needs it.** It is now told to use
  one when the task or you name it, when the job was given it, or when only it has what the work
  needs, and to do the rest on the computer Tenant runs on, where on a Mac commands run in the
  sandbox, and never to move work to a machine because this computer refused it. Helpers,
  relays and scheduled jobs that reach a machine are told the same. This is guidance to the
  model, not a check: each machine's permissions decide as before, and jobs already placed
  stay where they are. **A command that does run on a fleet machine is still not sandboxed,
  on a Mac either,** unless the `sandbox` key of that machine's `child.json` says so. Name
  the machine in the task when you want something run there, and in the prompt of a scheduled
  prompt job (TEN-747).
- **Security: a command that names a secret file is refused.** `os_exec`, `os_python` and a
  line typed into a background command are refused before any approval when their text names
  a file the file tools refuse as secret, by absolute or relative path and in any letter
  case. Before, a file `os_read_file` refused could be read with `cat` or `Get-Content`,
  with `exec` on Allow and also on Ask, where a read-only command runs without a request.
  Each refusal of a secret is `security/4401`, and the second for one entry of the list in
  one conversation fires the new built-in alert `secret-file-retry`. **New conversation** and
  `/clear` start that count over; a reopened conversation keeps its own. A shell job the agent
  adds or edits for this computer is refused the same way, and a fleet machine refuses such a
  command at every run of a job placed on it. This is a check of text and not a boundary:
  `SECURITY.md` lists what it cannot see, and an enforcing sandbox, now the default on
  macOS, is what keeps a command from these files. What stops working through the agent:
  `ssh -i` with a key in `~/.ssh`, and any other command that names a file in a credential
  store (TEN-748).
- **Security: a call on a fleet machine that can change a privacy or browser security
  setting asks every time.** With commands allowed on a machine, the agent could turn on a
  browser's automation switch, run `tccutil`, or read and write the macOS privacy database
  there without a request. A command, typed text or a write's path that names one of these
  now asks, whatever the machine's scheme allows, and the card says why. **always** saves
  nothing, no allow rule answers it, a deny still refuses, and a scheduled job is refused.
  A job the agent places on a machine is read for the same names, and asks. An approved call
  is `security/4326`. It reads names in text; `docs/fleet-runbook.md` lists what it misses
  (TEN-734).
- **Fleet: the model sees a machine's screen.** The picture of a look, and the one after each
  action, now comes back over the link and reaches the master's model: at most four pictures
  and 1.5 MiB an answer, sized on the machine. A picture leaves a machine only with a call
  its master approved. One that cannot be shown makes the call a failure whose first line
  says why, and is logged as `fleet/2203`; before, the call passed as a success with a note.
  Two things change for an existing fleet. `fleet_call` of `os_read_image` and of
  `web_screenshot`, which ask nobody, now fails and says so: the picture stays on the
  machine. And a look fails when the master or the machine runs v0.4.3-rc.2 or older, with
  an older machine only after you approved it, so update both sides. A machine's audit log
  notes each picture's size and SHA-256, never the picture (TEN-729).
- **Fleet: a helper works with the fleet as the agent that started it does.** A helper from
  `spawn_agent` gets the fleet tools its starter has at that moment, under the same origin,
  machine settings and approvals. The fleet log (`agent`) and a machine's audit log (`by`)
  name the agent that made a call. A task that names a tool the helper would not have is
  refused before anything starts, with the names.
  **`ssh`, `scp` or `sftp` from this computer to a fleet machine now asks first, every
  time** (`os_exec_around_fleet`, `fleet/2204`), because such a command is in no machine's
  audit log and its pause and ceiling do not apply. `exec` on Allow does not answer it; with
  `exec` on Ask there are two requests; a tool rule with that exact name allows it for good, and
  a rule that denies `os_exec` or the command refuses it without asking.
  A scheduled job's agent is refused, and so is a shell job the agent makes: give the job the
  machine and let it use the fleet tools. A shell job of your own is not read for this. An
  alias from the ssh configuration is seen: Tenant asks `ssh -G` where the destination goes,
  which runs before you are asked and opens no connection to the machine. A command that brings
  its own settings (`-F`, `-o ProxyCommand`) asks whatever its destination, once the fleet has a
  machine, and so does one whose destination is written by a `$(...)` or a backtick. On macOS the
  lookup runs in the command sandbox, without the network. It is a rail and not a boundary: another DNS name for the machine, for one, is not
  seen (TEN-747).
- **Fleet: a Mac asks for Screen Recording and Accessibility on its own screen.**
  `tenant child install` ends by having macOS ask for both, one list after the other, with
  computer use still off, and at a terminal it waits for the answer. Turning computer use on
  for a Mac, there or from its master, checks both and has macOS ask for what is off; with
  both on nothing is asked. `tenant child desktop enable`, which used to return at once, now
  waits for the answer at a terminal when a permission is off: Ctrl-C ends the wait and not
  the requests, and it exits 0 either way. `tenant child desktop access` asks again. A Mac's page on the
  master shows what macOS allows and has **Ask on its screen** (a signed-in browser, computer
  use on), and a screen tool refused there tells the model that no command grants it. A
  profile template for managed Macs is in `scripts/macos/`. macOS gives the two permissions to
  the Tenant binary, so a command run on that Mac under a `full` ceiling is expected to reach
  the screen whatever the computer-use switch says; a `no-exec` or `read-only` ceiling closes
  that.
  Expect both to be off again after an update, until Tenant is signed with a Developer ID.
  The request has not been tried on a real Mac's service yet (TEN-733).
- **Scheduled jobs: defaults, and settings of a job's own.** You set whether jobs make changes
  (`execute`), which fleet machines and groups they may reach, allow or deny for each kind of
  action, and what your agent may schedule. A job follows the defaults or has its own value
  for each, from its next run. `/cron defaults` and `/cron job <id>` show and set them, and
  `/cron fleet` takes groups too. In `config.json`: `cron.defaults`, `cron.agent_may`,
  `cron.jobs[].use_default` and `cron.jobs[].permissions`. A changed default is
  `security/4706`, a job's own setting `security/4702`. An update opens nothing: jobs you
  have keep their own execute and machines, and the first defaults are the old rule.
  `sandbox`, `mcp` and `computer` actions are blocked for every job, and Tenant's own
  config, data and install folders and commands such as `tenant update` stay closed to a job
  that is allowed irreversible actions (TEN-744).
- **Your agent schedules within what you set.** `cron_add` takes `exec`, `kind`, `machines`
  and `runs_on`, and `cron_edit` is new. In the terminal app and in Chat in a signed-in
  browser, the scheduled-job settings decide each change: allow makes it unasked, ask shows
  one card with the whole job, deny refuses and names the setting; turning a job off or
  removing it is then asked about, not refused. A job the agent adds or edits never gets more
  than the defaults. For a job with execute, allow becomes ask once the
  task has used any tool other than the cron ones, or while a `/goal` loop runs. This
  replaces the fixed rule that the agent never makes, turns on or runs a job that runs
  commands (TEN-670), but opens nothing until you change it: `host` starts at ask, and
  `host-exec`, `fleet` and `fleet-exec` at deny. From a chat relay, a scheduled job or a
  script with the API key the agent still cannot. A shell job for this computer that opens
  `ssh`, `scp` or `sftp` to a fleet machine is refused whatever you allow (TEN-745).
- **The Scheduled jobs page shows and sets all of this.** A **Defaults for jobs** card with
  **Edit**, and **Permissions** on each job, open a popup where every control saves at once.
  The add form has the same settings. They take a signed-in browser; the API key alone gets
  403. Fixed: with **Scheduled jobs may make changes** off, the page said that a job which
  makes changes still runs and can only look things up. It fails, and its card now says so
  and greys **Run now**. Fixed: a long last-run error on a job's card, or the missing-user-ID
  line on the access page, pushed the page sideways on a phone; it now wraps (TEN-746).
- **A scheduled job can run on a fleet machine.** Place a command with
  `/cron add on=<machine> <schedule> | <command>`, with **Where** on the Scheduled jobs page,
  or let your agent do it. The machine runs it by its own clock, link or no link, under its
  own pause, ceiling, tool list and sandbox, and reports each run to the master once:
  `cron/1003`, `cron/2011` when it failed, and `cron/2012` for runs it missed, which fires
  the new built-in alert `fleet-job-missed`. The page and `/cron` show how each job stands on
  its machine, and **Runs** opens its records. **A machine that cannot reach its master keeps
  running the jobs it was last given**, after a revoke too; `tenant child pause` on the
  machine stops them. A machine on an older Tenant takes none and shows `not placed`. The
  jobs are in `cron.machine_jobs` in `config.json`, which an older Tenant drops when it
  saves; new files are `child-jobs.json` on a machine and `fleet-jobs.json` in the master's
  data folder (TEN-743).
- **Chat: `/clear` typed in the message box starts a new conversation.** It was sent to the
  model as a message, and the old conversation stayed. `/new` and the **New conversation**
  button are the same thing, and `/new` works in the terminal app too. The next task
  starts without the old messages, but nothing is deleted: your agent may still recall that
  conversation from memory, and the page and the terminal app say so. What `memory_recall`
  found in the earlier conversation can be found again in the new one; it was skipped as
  already seen until Tenant restarted. Any other line that starts with `/` is no longer sent
  to the agent, also behind `!big` or `!local`: the page says so and keeps it in the box. To
  send one as a message, put a word first. A clear now also drops the prompt router's memory
  of the old conversation, a pinned role included. Fixed: after a tap on a button or a form
  the agent drew, what you typed next was sent as that tap's message again until the page
  was reloaded (TEN-730).
- **Chat: a message sent while the agent works joins the running task.** It was refused. It
  waits above the box, marked "waiting", until the agent finishes the step it is on, and then
  shows in the conversation marked "added mid-task"; up to eight can wait. A tool or a request
  for your OK finishes first, but a reply being written is thrown away and started again with
  your message. If the task ends first, the message starts the next one, while a browser is
  still signed in. **Stop** does not send what was waiting, and shows it. Security: a late
  message could be read by a later turn of another kind. A dashboard task now reads only its
  own messages, and one added to your task without a signed-in browser is refused and
  recorded. `POST /chat/interject` answers 409 with the reason when it adds nothing
  (TEN-736).
- **Chat: a context meter and the terminal app's chat commands.** The percent beside the
  message box shows how full the model's context is; click it for what fills it, and for
  **Compact** and **New conversation**. The box takes `/clear` (or `/new`), `/compress` (or
  `/compact`), `/expand`, `/whoami`, `/ack`, `/undo`, `/image <path>` and `/help`, from one
  list shared with the terminal app, and typing `/` shows them. They take a signed-in
  browser. `/image` reads any image file on the computer running Tenant by its full path,
  with no request, unless the file is on the secret list. New route: `POST /chat/compact`;
  a slow command's result reaches `/ws` clients as an event of kind `command`.
  Changed in the terminal app too: `/compress` is refused while a task runs, a task that
  starts during one waits for it (it could lose the task's newest messages before), and Esc
  ends a running `/compress` or `/expand`, as **Stop** does in Chat. **Stop** and Esc also
  end a task that waits for a compaction started elsewhere. When only old tool results could
  be shortened, `/compress` says so instead of "nothing to compact yet" (TEN-737).
- **A running task keeps the start of its prompt fixed, so a model server's prompt cache
  survives it.** The soul, the user profile and the project notes are read once when a task
  starts. They were read at every model step, so a profile refresh, a saved fact or a soul
  edit in the middle of a task made a self-hosted server read the whole conversation again.
  A change made during a task now shows from the next message. Where the server reports it,
  the turns log says for each model step how many prompt tokens came from its cache
  (`turns/1007`); vLLM does when started with `--enable-prompt-tokens-details` (TEN-731).
- **A reasoning effort now reaches a self-hosted vLLM server.** `/reasoning` works with a
  provider of kind `vllm` and offers `none` to `max`, sent as `reasoning_effort`. Before,
  such a server was sent no effort at all. For an existing setup: a `reasoning` value
  already in `config.json` for a `vllm` provider now applies, and one that is not a vLLM
  level is not sent (`model/2006`). The picker's first row is now `default`, which sends
  nothing. The prompt router does not raise the effort on a self-hosted provider. An empty
  message is no longer sent to the server's `/tokenize`, which refused each one. What was
  measured, and what is still open about long waits, is in
  `docs/qa/2026-12-24-model-wait.md` (TEN-732).
- **Fixed: memory jobs failed on a model server that refuses `guided_json`.** Tenant no longer
  sends that field. Distillation, consolidation, reflection and the soul nudge send a
  provider of kind `vllm` their JSON shape as `response_format`; a server that refuses that
  is asked once more without it, and from then on in the prompt alone (`model/2015`). Every
  other provider is asked in the prompt alone.
  **`tenant doctor --fix` now also repairs the log book's search index.** The integrity check
  says when only the index is damaged. The repair sets a copy aside as
  `logbook.db.corrupt-<time>-index`, which needs as much disk again as `logbook.db`, and
  rebuilds the index from the events while Tenant keeps running (`security/4907`).
  `tenant privacy forget` warns when set-aside log book files exist, since it does not change
  them (TEN-735).
- **Fixed: forgetting one episode left part of its task in the archive.** `tenant privacy
  forget --episode`, and an episode found by `--match`, stopped at the next user line, so a
  message added while the task ran, or a judge's nudge, and everything after it stayed on
  disk. The whole task now goes. The dashboard's view of where a fact came from shows the
  whole task too.
- **Reopen a past conversation from the dashboard.** Under `tenant serve`, **Conversations** on
  the Chat page lists your last 30, the one you left with **New conversation**, `/clear` or
  `/new` included: the first words or the name you gave it, when it was last used, its messages
  and a rough size. One click opens one, and your next message continues it. Every open Chat
  page follows, on every device. The rows are greyed out while your agent answers, and only a
  signed-in browser can list, open or rename. **Rename** gives a name of up to 80 characters,
  which `tenant privacy forget --session` removes with the conversation. While one opens, Chat
  takes no new message on any page; a long one is summarized as it opens, which can take a
  couple of minutes, and **Stop** ends the wait. Every tool call comes back with its result, or
  with an error saying it was interrupted, and what was read keeps its data labels. A picture
  comes back as a line naming the saved file, so the model no longer sees it. "Allow for the
  rest of this session" now also ends when an earlier conversation is opened, and the card says
  so. On Chat, `/ack` and `/undo` mark the last answer of the open conversation. New events:
  `turns/1302` and `turns/2302` (TEN-740, TEN-741, TEN-742).
- **A new conversation is a new session.** **New conversation** and `/clear` now start a session
  with its own archive file (`archive/YYYY-MM/<session>.jsonl`). One file held everything since
  Tenant started, and a compaction after a clear could summarise the cleared conversation back
  into the prompt. Session ids are random; they were taken from the clock and could repeat. Each
  archive line says where its session came from (`origin`: `operator`, `relay` or `sub-agent`);
  older lines have none. What was kept per session starts fresh too: `os_python` gets a new
  runner, and `team_await` reports only helpers started in the conversation that asks. Approvals
  for the rest of the session stay. A compaction reads at most the newest 8 MiB of the
  session's archive (TEN-739, TEN-741).
- **A sub-agent on your own models is handed what its parent read, without asking.** A
  `spawn_agent` task that quoted a file, a note or a memory needed an approval, so a run
  with nobody to ask (`tenant orchestrate`, an exec cron job) could not delegate anything
  it had read: the spawn was refused, and after two refusals the turn ended with an empty
  answer. Tenant now tells model providers apart. The self-hosted kinds (vLLM, Ollama,
  llama.cpp, an OpenAI-compatible server) are internal and the hosted ones are external;
  `"scope": "internal"` or `"external"` on a provider in `config.json` overrides that for
  its endpoint. A spawn whose sub-agent can only reach internal models is not asked about.
  The sensitivity label still travels with the task, so the sub-agent's own web, messaging
  and MCP sends of that text are checked as before, and a sub-agent that can reach an
  external model (its own, a fallback or a routed one) still asks.
- **`tenant orchestrate` obeys the saved `egress` permission.** It had no way to answer
  the sensitive-data check, so it refused every command, search or message that repeated
  anything it had read, a file's name included, whatever `/permissions` said. It now reads
  the `egress` mode saved for its agent: `allow` lets the call through, `ask` and `deny`
  refuse it, since there is nobody to ask. A vault secret is still refused outside the two
  tools made for one, as in an exec cron job, and each decision is in the security log.
  Nothing changes for a machine that never set `egress` to `allow`.
- **A turn has no step limit unless you set one.** The default ceiling of 16 planner↔tool
  steps a turn (5 for the built-in sample profiles) is gone, and so is the upper bound
  of 200: long agentic tasks run for as many steps as they need. Set a limit with
  `/ceiling <n>`, the dashboard's Models page, `plan_loop_ceiling` in `config.json` or
  `--plan-loop-ceiling`; `/ceiling off` or 0 removes it. A saved limit keeps working as
  before. Without one, a turn still ends on the repeat guard, a request timeout or a stop.
  **Scheduled jobs** keep their run limit, 15 minutes unless `cron.per_run_minutes` says otherwise. A run
  that reaches it during a model call ends without an answer; before, a long run was often made to answer at
  step 16. Raise the limit for a job that needs longer, or set a step limit.
- **`tenant orchestrate` no longer ends a run while helpers are still working.** If the
  orchestrator stopped calling tools while a sub-agent was still running (a model sometimes
  ends on a note to itself), the run ended and the helper was cut off mid-work, so files it
  was building were never delivered. The orchestrator is now told which helpers are still
  working and asked to wait for them or cancel them, up to three times, before its answer
  is taken as final.
- **Quality and improvement are two switches.** `improve.quality` stops the scheduled check run, the
  grading of turns and taking in the day's work; `improve.improvement` stops everything that writes
  or tests changes: proposing and checking skills, reflection, the soul nudge and the improvement
  loop. Both are on unless set to `false`, both are at the top of the Quality page, and neither
  needs a restart. Next to them: how many runs go at once (`improve.at_once`, 4 unless set, now also
  the default of `tenant improve loop --at-once`), a time limit for a night's improvement work
  (`improve.time_limit`, none unless set; what was cut goes on the next night), and whether a
  change the loop kept goes live by itself, as it does unless set, or asks first (`improve.approval`:
  `"ask"`). `improve.auto_accept` stays the setting for proposed skills only.
- **The day's work becomes checks by itself.** `tenant improve intake` looks at the jobs you gave the
  agent in the last 24 hours and makes checks without points of the ones that can be done again: the
  request stands on its own and the run used only tools a check run has. Turns in trouble go first,
  for two thirds of the picks at most. The checks wait for your OK, or go live at once with
  `--accept`. At most 40 live checks come from it; the oldest move to `retired/`. The Quality page has a
  button for it, and `improve.intake_every`, `improve.intake_accept` and `improve.intake_max` run
  it in the background (off by default). `tenant improve check draft --marked` no longer asks again
  about a turn that does not stand on its own.
- **A check of your own needs no points.** Leave out `expected.points` and the check is judged by
  comparison: the improvement loop pairs each run made with a change with a run made before it and
  asks a model twice, with the two swapped, which work a demanding client would rather receive. A
  pair counts only when both answers agree and at least one is clear. A change is kept when it wins
  two pairs or more and loses none on the shown checks, and does not lose more than it wins on the
  held-back ones (`held_back: true` or `false` in the check, else by id). The judge is the quality
  model when there is one and `egress` is allowed. `tenant improve loop list` and the Quality page show
  pairs won, lost and tied; they are never added to a points total, and with both kinds of check in
  a loop both must say so for a change to be kept.
- **The improvement loop.** `tenant improve loop` works on your own live checks: it runs them
  three times, has a demanding reader list what the delivered work lacks, has a model write one
  change to the skills and the standing instructions from that and from the points that failed,
  and runs the checks three times with it. Points that are held back are never shown to it. A
  change is kept only when at least two more checks pass in an average run, shown and held
  back together, and neither kind falls by more than one; it then waits for `tenant improve loop apply`,
  or goes live at once with `--yes-apply`. `list` and `show` print the record of each loop, and a
  loop that was stopped goes on where it was. New setting `improve.loop_every` (off by default)
  runs one loop a pass in the background. A work check's run now has its skills as files in
  `skills/`, `tenant orchestrate` takes `--soul-instructions <file>`, and a check run that could
  not be graded is run once more and never stored as finished. A loop refuses to start when a check
  cannot be run as things stand, stops when the checks, the configuration, the models or Tenant's
  version change under it, and ends a change whose runs fail on two passes in a row (`could not be measured`).
- **Improvement loops on the Quality page, and a loop knows what was tried.** The card
  "Improvement loops" lists the newest 20 loops with what each changed, its gains and its
  counts. Apply and Dismiss are in the row of a change that waits, and "Run a loop" starts one on
  all your live checks. The model that writes a change is now told what earlier loops on the same
  checks changed and what was measured, so it does not propose the same change again.
- **Some points of your own checks are held back, and a measured skill shows two gains.** A
  check can name points to hold back (`expected.hidden`); without a list, about half of the
  checks are held back whole, by id. `tenant improve effect`, the Quality page and the
  `candidate-check` job give the checks gained on the shown points and on the held-back ones,
  and a proposed skill goes live by itself only when the two together gain at least two checks
  and neither falls by more than one. `tenant improve check grade <id> --files <folder>` grades delivered files
  against a work check without running it. A work check whose run ends with an error is now
  ungraded, not failed.
- **A quality check can be graded on the files a run delivers.** A check of your own can have a
  `work` block: a folder of source files beside it and a time limit of its own (four hours
  unless set). Its points, up to 60, are graded against the delivered files, read as text
  (workbooks, Word documents, CSV and other plain text), and the report says how many files
  there were, and why a check was skipped.
- **Checks that do real work can run.** With `improve.work_checks` on (off by default), each such
  check is done by a `tenant orchestrate` process in a private folder with a fresh data dir, the
  agent's skills and commands allowed, when a skill is measured and with
  `tenant eval --subset own`. What it delivered is kept in `<data>/eval-artifacts/work`.
  `tenant improve check import <folder>` brings such a check in with its source files;
  accepting or dismissing it moves them along. Source files with a `skills` folder of their own are
  refused, because a run's skills are written there.
- **Checks from your own work on the Quality page.** A new card under Skills lists the
  proposed and live checks with their points and full requests, with Accept and Dismiss in
  the row. "Draft from good answers" does what `tenant improve check draft --marked` does, in
  the background, and the card shows how many were drafted or why it failed. A check file
  that cannot be used is shown with the reason.
- **Quality checks from your own work.** `tenant improve check draft` turns a turn you were
  happy with (`--run <id>`, or `--marked` for the ones you marked good) into a quality check:
  the request, and 4 to 10 points a good answer must contain. A draft waits in
  `<data>/eval-checks/proposed` until you `accept` it; `list`, `show` and `dismiss` do the
  rest. Each point is graded pass or fail on its own. Accepted checks run with
  `tenant eval --subset own` and when a skill is measured, where every point counts as a
  check; the nightly run leaves them out. A skill whose text holds one of your checks' ids,
  prompts or points is refused like one that names a built-in check. Without the saved
  `egress` permission set to allow, the agent's own model drafts and grades them, not the
  saved quality model.
- **A proposed skill is run for real before it can go live.** New setting
  `improve.candidate_every` (off by default): a `candidate-check` job measures one proposed
  skill a pass, three runs with it and three without. While it is on, auto-accept no longer
  switches a new skill on at once: the skill waits for its check and is accepted afterwards
  only on a clear gain (at least two more checks passed in an average run with it than
  without it). One that made the checks worse stays off, anything in between waits for you,
  and the measurement is on the Quality page either way. A skill whose text names a quality check is refused unmeasured.
- **The agent cannot read the checks made from your work.** Its file tools could read
  `<data>/eval-checks`, the points a check is graded on included, during the check itself.
  That folder is now one the file tools never read.
- **A skill measurement stopped part-way is not saved as finished.** A run that was cancelled
  or timed out came back as a short report with no error and was stored as a complete run, so
  a repeat of the measurement kept it. It is an error now, and the run is done again.
- **Measuring a skill survives a crash.** Each finished run is saved as it ends, a repeat
  of the measurement does only the missing runs while the checks, the other skills, the
  instructions, the models and the configuration are the same, and one failed run is tried again before
  the measurement stops. The two files with measurements keep the newest 400 lines each, and the
  `eval_artifacts` retention of `tenant privacy` drops their old lines.
- **Security: the file tools and the wiki recognise a listed folder under any spelling
  the disk accepts.** On macOS a folder name written with a ligature or a sharp s opened
  the same folder but got past the deny, protected and secret lists, so `os_read_file`
  could return a file from a secret folder without asking. Every existing folder above a
  target is now compared with the lists by identity, before anything is opened or created,
  and the deny list ignores letter case on every system. A path by inode number (`/.vol`
  on macOS), which has no folders above the file to compare, is always refused, in
  `tenant os` and on a fleet machine too. A listed
  folder that does not exist yet is still matched by name only (TEN-709).
- **Security: `wiki_save` stays in the wiki folder and obeys the file tools' lists.** It
  refuses a path through a link before it asks, creates nothing outside the wiki, writes
  through a handle that cannot follow a link, and refuses what the deny, protected and
  secret lists cover. It does not overwrite a note that is a hard link, and it removes a
  new note it could not finish writing (TEN-709).
- **Security: a new or changed MCP tool is accepted by the definition you read.** The
  request cut the description at 300 characters and left out the schemas, while accepting
  gave the model all of it. The request now shows the whole new description and schemas,
  the new definition first, with hidden characters as escapes. A change to a tool's output
  schema is held too; a tool whose output schema differs from the one on record asks once
  after this update. A definition over 16 KiB is refused without asking and stays held,
  even when a rule allows it. The new `/mcp held <label> [tool…]` shows each held
  definition whole with a mark, `/mcp confirm <label> tool@mark` accepts only that
  definition (a mark stops working when the definition changes or Tenant restarts). The
  dashboard's Remote services page shows held definitions whole, **Accept** takes only
  what it showed, and **Reconnect** there no longer accepts held tools. `/mcp add <url>`
  again in the terminal and `tenant mcp connect` still accept the server's whole current
  list, and so does `/mcp confirm` with no mark. A tool whose name has a space or a blank cell in it is
  left out of the printed command and accepted on the dashboard, and a tool's name can no
  longer add a line of its own to `/mcp` or `/tools`: line breaks, hidden characters and
  spaces in it are shown as such. On Discord, Telegram and iMessage a held
  definition is offered for approval only when all of it fits the message; otherwise the
  message says where to read and accept it (TEN-751).
- **Security: commands in the macOS sandbox can no longer read the machine's keychains.**
  `/Library/Keychains`, the privacy-permission databases, the Touch ID records and
  Tailscale's folder are always denied, and the file tools refuse them too, on a fleet
  machine as well. A `container` profile that grants a folder above them still loads; its
  commands are refused when they run (TEN-711).
- **Typed text is kept in fewer places.** The answer to `os_process write` gives the size
  of what was sent, not the text. A fleet machine's audit log writes text typed with
  `os_process`, `web_fill` or `desktop_type` as `[not kept, N bytes]`, and that record's
  hash is of the arguments as written. `runs.redact_tool_bodies` now also drops the text of an
  approval request from the run record; the action and the outcome stay (TEN-750).
- **A schema-changing SQL statement over 16 KiB is refused without asking**, even when a
  rule or mode would have allowed it, because it could not be shown whole (TEN-752).
- **Faster, cleaner answers when a turn runs out of steps.** The final answer is asked for
  with the turn's tools still listed and tool use switched off, so a self-hosted server
  can reuse its prompt cache. If the reply is only a tool call or empty, or the server
  refuses that request, or the reply makes a tool call after a sentence, Tenant asks once
  more without the tools (`turns/2114`); a server that is down or rate limited is asked
  once. A reply that is only a tool call is no longer shown as the answer: Tenant says the turn ran
  out of steps and quotes up to five of the turn's latest
  tool results, each named and marked as unchecked tool output; results marked sensitive
  are counted, not shown (TEN-710).
- **Fixed: a sub-agent can read the skills of the agent that started it.** Skills are
  stored per agent and each sub-agent has a name of its own, so `skill_read` answered
  "There is no skill named …" and no skill was offered to it. A sub-agent now reads, and
  is offered, its orchestrator's skills, under the same rule as the orchestrator: only
  one the operator trusts. What a sub-agent saves with `skill_save` stays under its own
  name, untrusted.
- **The Quality page lists the skills that wait for you, and what each skill is worth.** A
  Skills card shows the skills waiting for your OK or your review (not the ones you
  imported), with Accept, Trust and Dismiss in the row, and every skill that has been
  measured. Measure runs the same quality checks with the skill and without it, three
  times each, in the background, and the row then shows the difference in points, how
  many checks were compared, and which ones got better or worse. A check counts as
  changed only when it changes in most of the runs, and the row is coloured by the checks
  that changed, not by the points, since a model that answers differently from run to run
  moves the average by itself. `tenant improve effect <skill>` does the same from the
  command line. A skill that waits is measured as if it were accepted; nothing about it
  changes.
- **Tenant can grade its own turns, and a verdict is kept with each turn.** With
  `improve.grade_every` set (for example `"24h"`; off by default), a self-improvement job
  goes through the turns not graded yet, at most 40 a run, and asks a model the four
  questions the judge asks: is the request done, is every part done, does the answer
  claim an action no tool call shows, did it hand the work back. The verdict (done or
  not, and what is missing) is stored on the turn's run record, shows in
  `tenant runs export` and in `tenant improve evidence`, and the soul nudge reads it. A
  chat or a plain question is marked as no task. The judge's own verdict on a turn is now
  stored the same way, and such a turn is not graded again. The grader is the agent's
  own model. A quality model (`/eval model`) grades real turns only when the saved
  `egress` permission is allow; otherwise the agent's own model does and the job says so.
  With `runs.redact_tool_bodies` on, the verdict is kept without its reason.
  `tenant improve grade` runs it once by hand.
- **A run record says how long each tool call took.** Tenant timed every tool call for
  its live view and then dropped the figure. It is now kept on the call (`took_ms` in
  `tenant runs export`), and the self-improvement evidence uses it: a case says how many
  of its tool calls took over 30 seconds and which was the longest, and such a step is
  shown with its time. Waiting on a helper (the `team_` tools) is not counted as slow.
  Records written before this have no times.
- **Fixed: the self-improvement jobs read the newest turns, and the soul nudge sees how
  they went.** Skill induction, the soul nudge and reflection asked for a number of
  episodes and were given the oldest ones, so once an agent had more turns than a job
  scans, its new work was never looked at. They now read the newest. The soul nudge's
  proposer used to get the first 100 characters of each marked prompt. It now gets cases
  from recent work, the most troubled first: the request, the steps and how each ended,
  the answer, and what is known about the turn (marked good or bad, the run failed or was
  cut short, tool calls failed or were denied, sub-agents failed, and the steps that
  failed inside them). When `improve.profile` names a model other than the agent's own,
  the cases leave out what the tools were given and what they returned. The new
  `tenant improve evidence` prints the same cases.
- **Fixed: with computer use on, a strict self-hosted model server refused every turn.** A
  server that checks tool definitions strictly (vLLM with a Mistral model) answered 400 to
  any request that carried the screen tools, because `desktop_look` was sent with
  `"required": null`. It is now sent with an empty list.
- **Fixed: a scheduled job that may use the computer was working blind.** The pictures of the
  screen never reached the model in a scheduled job: they were dropped with `turns/2110`, "no
  attachment store on this agent". Scheduled jobs now keep the pictures their tools return in
  `<data>/attachments`, like a conversation does.
- **Fixed: on a self-hosted model, a tool that returned nothing could end the turn with
  `400 'content'`.** A tool result with no text was sent to the server without its
  `content` field, and a server that checks the chat format refused the request. The
  field is now always sent, empty when there is no text; only a reply that is nothing
  but tool calls still leaves it out (TEN-757).
- **Fixed: `/clear` could empty the conversation under a turn started from the
  dashboard.** A clear is refused while any turn or `/compress` is running, and says so.
  The Chat page's **New conversation** button is now in the terminal app's own dashboard
  too. A webhook job fails with a reason if the previous call's conversation could not be
  cleared (TEN-752).
- **Fixed: with the `gemma` tool format, a link holding `?to=`, `?goto=` or
  `?redirect_to=<tool name>` in a reply could be read as a tool call**, and cut-off Mistral or Llama call markup could be shown as the
  answer (TEN-710).
- **Chat catches up when its page comes back.** Tool calls and answers that finished while
  the tab was hidden, the connection was down or the page fell behind appear without a
  reload, and what you were typing stays. A late event from the conversation before a
  clear no longer lands on the emptied page, the judge's "not confirmed" note stays on its
  answer after a reload or a reconnect, and a form the agent has just drawn can be
  answered at once (TEN-752).
- **The dashboard shows a message banner only when it issued it**, so a crafted link can
  no longer put its own words on a page, and a link to a Logs view that does not exist no
  longer shows the link's words (TEN-752).
- **Fixed: a stop that ran out of time while saving tool statistics was reported as a
  crash.** The boot record is now written first. The tool list shows a recall tool as off
  when only the hard-turns model could use it and no turns are routed there, and a skill
  that needs such a tool is then not offered (TEN-752).
- **Fixed: `tenant doctor --fix` could leave a folder unusable** if it replaced a file
  while the permissions were being repaired (TEN-709).
- **Fixed: `tenant serve | tee file` could end without a clean stop.** Ctrl-C also ends
  `tee`, and serve was killed the next time it printed, before any stop step ran, so the
  next start logged `system/3`. `tenant serve` and `tenant child run` now carry on when
  their output closes, and stop properly. Commands that only print, such as `tenant logs`,
  still end on a closed pipe.
- **Fixed: a stop that ran out of time was reported at the next start as an unexpected
  end.** The last fifth of the stop budget, at most one second, is now kept for a final
  `record` stage that writes the tool statistics, the log book and the boot record. The
  `system` log still names every step that was abandoned or skipped, and serve still exits
  with an error.
- **Security: a fleet command too long to show whole is refused, not cut.** A request
  from a fleet machine was cut to 8,192 bytes before allow rules and the approver saw it,
  and the machine then ran all of it: with an allow rule on the harmless start of a long
  command, its end ran with no prompt. A request over 8,188 bytes is now refused without
  asking, even when a rule or mode would have allowed it, by the machine, or by the
  master for an older machine, and the tool's answer
  says why and what to do (put the script in a file, then run the file). A
  schema-changing SQL statement, and a `fleet_call` to a tool Tenant does not ship, are
  now shown whole when they ask for approval; they were cut to 200 and 1,024 bytes.
- **Approval requests show and record more.** A request from a fleet machine now carries
  the machine's folder or size line, marked `The machine says:`; an older master or
  machine keeps working without it. A request to type into or stop a background process
  names the process, shows what will be typed and says how many lines it is. A request to run Python code ends with a
  line of Tenant's own about the runner it uses, and a request to run a command again
  outside the sandbox names the folder that run really uses. The Security log's approval
  events (4101 to 4105), the approvals feed and the run record now hold the line shown
  beside a request; `runs.redact_tool_bodies` drops it from the run record. Text typed
  into a process is the exception: it is on the card and not in those records, which say
  how many bytes, how many lines and into which process and end `[more was shown]`.
- **Approval cards on chat services are harder to mislead.** On Discord the request and
  Tenant's own line are shown in code blocks, so markdown in a command cannot hide or
  restyle part of it. On Discord, Telegram and iMessage a long request now shows its
  start, its end and, on a line of its own, how many characters are missing, and a long
  run of spaces shows as a count such as `⟨5000 spaces⟩`. A chat service keeps in its own
  history what a card showed, typed text included.
- **Fixed: the first file sent to a chat relay after a start could fail with "download
  failed".** The clean-up of old files could remove the day's inbox folder while the file
  was being saved to it (TEN-749). The clean-up now leaves the folders of today and
  yesterday in place.
- **Tool lists show the recall tools as off when the model's context is too small for
  them.** The Tools page, `/tools` and skill search give the reason, as they do for
  `tool_script`, and `GET /api/tools` carries it in `note`. Whether `script_tools` is on
  for another provider is now read when the list is built, not once at start.
- **Dashboard Chat: a clear reaches every open page.** A new conversation, started from
  the button or with `/clear`, empties every open Chat page, a hidden tab when it is shown
  again, and drops a message that was queued to interrupt the old conversation. The count
  on a folded group of tool calls stays right after the page reconnects. A stopped answer
  with no text leaves no empty bubble. Turning the dashboard off closes its `/ws` socket
  too, and a model server that was being added is still saved.
- **Tool calls and records.** A direct tool call that the data-flow check blocks now logs
  `turns/3101`, as a script's call does, and so does one whose arguments fail
  validation. In the text tool formats, `"arguments": null`
  counts as absent, so arguments written beside the tool's name are kept; the envelope
  keys `type` and `id` written beside the name are dropped when the tool's schema refuses
  extra properties. A file that fits in one read and whose own last line looks like a
  paging note is followed by a line saying the file ends there.
- **Fixed: stopping Tenant with a dashboard page open took five seconds and looked like a
  crash.** A page with a live stream (Chat, Logs, Approvals, Research) held `tenant serve`'s
  stop for the whole 5-second budget, so the stores, the log book and the boot record were
  not closed and the next start logged `system/3`, "The previous run ended unexpectedly".
  Open pages are now disconnected the moment the stop begins, and reconnect when Tenant is
  back; any other dashboard request gets 2 seconds to finish.
- **Fixed: a tool call the data-flow check blocks was missing from the run record.** It is
  now recorded as `denied`, whether the agent or a script made it. Log events for a tool
  call (`turns/1101`, `turns/3101`) and for a data-flow approval now carry that call's own
  id; for a script's call it ends in `.script-N`. The Logs page's Correlated tab marks the
  calls a script made with "via script".
- **An approval request shows what its detail leaves out.** A request to run a command now
  ends with the folder it runs in, `In the folder …` or `In the default folder (none was
  given)`, as a line of Tenant's own, so a line inside the command cannot pass for it; a
  request to write, append to or edit a file says how many bytes are involved, and an edit
  that changes every occurrence says so. It shows on the dashboard, in the terminal app
  and on Discord, Telegram and iMessage. On Discord, Telegram and iMessage, hidden
  characters in a request now show as markers such as `⟨U+202E⟩`, as on the dashboard.
  What allow rules and saved answers match on is unchanged.
- **Dashboard Chat: a New conversation button, and four fixes.** Under `tenant serve` the
  Chat page has a **New conversation** button that does what `/clear` does in the terminal
  app; it asks for a second click and is refused while the agent is answering. "Ran N
  tools" now counts every card in the group, a script and each call it made included, and
  the line names the tool that is still running, not the last one started; a `load_tool`
  or `tool_search` call no longer stays "running…" after it finished. After Stop, the next
  answer gets its own bubble; before, it was added to the stopped one. "Denied. Your
  agent was told no." no longer stays under the next request.
- **Fixed: the Tools page and `/tools` showed `tool_script` as on while `script_tools` was
  off.** It is shown as off while the key is off for every provider, and a note on its row
  names the key whenever the current model is not offered the tool. A script that calls
  `tool_search` or `load_tool` is now told to call the tool directly, as the entry below
  says, whether or not the turn offers them.
- **Fixed: a cut file read did not say how big the file is.** When `os_read_file`
  returns only part of a file, its note now gives the file's total size in bytes, for
  example `…[read stopped before line 3982; the file is 305780 bytes; next_offset: 3982]`.
  When a long result is cut again to fit the model's context, that note says the size it
  gives is the result's, repeats the file's size, and says from which `next_offset` the
  file goes on, so the model no longer takes one page for the whole file. `fleet_read`
  gives the size too when the machine runs this version; `fleet_copy` is unchanged.
- **Fixed: a tool call with its arguments beside the tool's name was read as a call with
  no arguments.** In the qwen text format, which the Claude Code backend uses, a model
  sometimes writes `{"name": "os_python", "code": "…"}` with no `arguments` object; the
  call reached the tool empty and was rejected for a missing argument, costing a model
  call. Such a call now keeps its arguments, as does one that puts them under
  `parameters` (qwen and GLM formats). A call that still arrives empty adds the key names
  of what the model wrote, never the values, to the backend's debug line.

- **Off by default: `tool_script`, a built-in script interpreter that calls Tenant's
  tools.** Set `script_tools: true` in `config.json`, or on a provider for its profile,
  and the model is offered `tool_script`, which runs a script in Starlark, a small
  language that reads like Python, built into the binary: no Python install and no
  sandbox are needed, on every OS. A script can call any tool the model can call directly
  in that step, writes and connectors included, by its name or as `call("name", ...)`,
  with named arguments (at most 64 KiB of them per call); it gets dicts and lists back
  from a tool that declares its result's shape and text from any other, and stops at the
  first failed or denied call with the tool's error; only what it prints goes back to the
  model. One model step can then make several tool calls through one script. A script's
  call is admitted exactly as the same call made directly would be: the same gate, the
  same approval prompt per call with the call's real arguments, marked "[from a script]"
  on every surface (terminal, dashboard, Discord card, iMessage), the same allow rules,
  the same data-flow check and the same exec profile; a turn's operator origin carries
  into its script's calls. Nothing a script reads leaves the data-flow window while its
  model step runs, and an approval's records say when a script made the call (`caller`
  on Security events 4101 to 4105, `via` in the run record). Calls that ran before a
  script stopped are not undone, and the error result names them. `tool_script` itself, `tool_search`, `load_tool` and
  `ui_render` answer "call this tool directly". At most 50 calls are allowed per model
  step, across all its scripts. Each script runs in a child process of Tenant with an
  empty environment, for at most 2 minutes of its own running time (time waiting on an
  approval or inside a tool does not count), and may allocate at most 1 GB in total:
  memory is not freed while a script runs, so a script that builds many large values in
  a loop reaches the limit even if it keeps little. A runner stopped by its time, memory
  or step limit (500 million steps), or by a crash, is logged as `turns/2113`.
  `tool_script`'s description says what Starlark lacks
  next to Python and lists the tools that declare a result shape. Each call shows in the
  run record and the logs like any tool call, with `via` set to `script`. With the key
  on, `tenant eval` offers `tool_script` to the planner, and each task's report has
  `tool_calls_by_name`, `script_calls`, `script_refused`, `script_syntax_errors`,
  `script_errors` (why each failed `tool_script` call failed, cut to 300 characters) and
  `egress_blocked`. The tool-loop subset gains three tasks that write to an in-memory
  record store and are scored by its final state: a fan-out of writes (tl-15), a
  read-transform-write (tl-16) and a create that fails once midway (tl-17). This replaces
  the Python trial of TEN-689: `os_python` is back to what it was before it (TEN-715,
  TEN-716).
- **Self-hosted servers switch to on-demand tool loading above 40 tools, like the rest.**
  On a vLLM, Ollama or llama.cpp server (or another OpenAI-compatible server set up as
  `openai-compat`), loading now turns itself on above 40 enabled tools, as on every other
  provider; before, it stayed off unless you set it. A provider's `lazy_tools_above` still
  sets its own threshold and a negative value means never (which also keeps the catalog
  and `tool_search` of a trimmed turn off); `"lazy_tools": false` turns it off for the
  install. On these servers a found tool still joins the tools array at the next turn, so
  the server's prompt cache is kept. Measured on a self-hosted vLLM server, three
  tool-loop runs each way: 36 of 42 tasks passed with loading on and 35 of 42 with it off,
  at about one extra model call per task that loads (TEN-696).
- **The `claudecode` provider's tool prompt says a result exists only once Tenant returns
  it.** The provider describes tools to the model in text, so the model could imagine a
  call and its result and answer from that. The tool prompt now ends with a line saying a
  tool's result exists only once Tenant returns it, and that nothing is to be stated about
  a file, record or page that no tool result shows. Before, Opus answered a file task
  (`tl-08-fanout-files`) with invented contents and no tool call in 3 of 10 runs; after, it
  did so in none of 140 task runs (TEN-694).
- **A tool the ranking leaves out of a turn can always be reached.** When a turn offers
  fewer tools than are enabled, on any provider, it now also carries the catalog and the
  `tool_search` and `load_tool` tools; before, a self-hosted model (vLLM, Ollama,
  llama.cpp, `openai-compat`) with ranking on had no way to reach a tool that was left
  out. An explicit `lazy_tools: false`, or a negative `lazy_tools_above` on a profile or
  provider, still keeps the trimmed list alone. The "tool surface ranked" log line now
  ends with the names the turn's first request carried, `skill_read` included (TEN-708).
- **One reply's repeated tool calls run once, and a reply runs at most 32.** A call
  identical to an earlier one in the same reply is answered with a note naming the call
  that ran, and calls past 32 (or `max_parallel_tools`, if a profile sets it higher) are
  answered with a note that they were not run. Repeats are matched on the arguments
  whatever their spacing, or a stringified copy. Every call still gets a result, and the
  notes follow the results of the calls that ran, so a model that pairs results with
  calls by position reads them in order. A new
  warning, `turns/2112`, says how many calls a reply asked for and how many were not run
  (TEN-695).
- **`tenant eval --out <path>` saves the report as each task finishes.** A run stopped
  half way leaves the tasks done so far, with their results and the totals to that point,
  instead of nothing. The file is written, empty, when the run starts, and replaced
  atomically after every task (TEN-696).
- **`wiki_read` follows links safely.** A symbolic link inside the wiki folder is resolved
  and refused if it leads outside the folder, and the file it reaches must pass the file
  tools' secret and deny lists, so the wiki no longer reads `credentials.json`, a settings
  file or one of Tenant's databases. Every way into the wiki (`wiki_read`, a peer's
  `peer_wiki_read` and the index behind `wiki_search`) asks the same check on the path,
  opens the file through a traversal-safe root of the wiki folder, checks the opened file
  and reads from that handle, so a folder swapped for a link in between cannot be read
  through; a refused note is not indexed. The check is in place before the index first
  reads, so a note the secret list refuses is never indexed at start-up, and the wiki the
  peer tools read through is checked too; a refused note indexed by an earlier version is
  dropped at the next reindex. The error names only the
  path asked for. A fleet child's wiki obeys its own lists (TEN-703).
- **The file tools refuse more of the files Tenant keeps open.** The databases a plugin
  holds open (iMessage's `chat.db` with its `-wal`, `-shm` and `-journal` files, and the
  SQL plugin's database given by flag, on a fleet child too) are refused, and so is
  `/dev` on macOS and Linux, since reading `/dev/fd/N` re-opens one of Tenant's own files
  and drops its database lock. What you attach yourself is refused only for those same
  secrets and open databases, not everything under the data and logs folders: a screenshot
  or a research note there can be attached or imported again, and a folder import names
  the files it refused (TEN-704).
- **A quarantined log book is off limits to the file tools.** `logbook.db.corrupt-*` and its
  `-wal`, `-shm` and `-journal` files are refused. Quarantine now moves the `-journal`
  too, and `tenant logs recover` with no file named picks the newest quarantined
  database by its exact name, not a leftover `-journal` or lock file (TEN-705).
- **`tenant doctor --fix` no longer drops a database lock.** The permission repair changes
  a file's mode by name, without opening it, so it stops releasing the SQLite locks that
  `doctor` itself holds on `episodes.db`, `facts.db`, `skills.db` and the log book
  (TEN-702).
- **`trust_annotations` can be set per local MCP server, and a job says what it was not
  offered.** In an `mcp_servers` entry it makes Tenant believe that one server's read-only
  marks however it was started; the `--mcp-trust-annotations` launch flag still applies to
  every server. `tenant permissions effective` shows it on the server's line, and
  `tenant security audit` warns for each server that has it. A scheduled job that names
  tools that exist but that it is not offered (it has no `exec`, and the tool needs
  approval) now logs the warning `cron/2005` and opens its run summary with the same line;
  before, the run was recorded as ok with nothing said. The connect line now reads "Connected to {server}: {tools} tools, {gated} need approval"
  (TEN-706).
- **`tenant mcp-memory` files its connector events, and start-up is quiet without a
  container engine.** The bridge logs from the same floor as `tenant serve`, so a server
  changing its tools (`mcp/1002`) is written down. `tenant serve` no longer warns "could
  not sweep leftover containers" when a `docker` command is installed but no engine runs. It stays quiet
  only when the engine is plainly not running: a stalled engine is reported, with the
  "stuck engine" fix, not taken for a missing one (TEN-700).
- **Tenant remembers the connector tool definitions you accepted, across restarts.** Each
  connector keeps a record of its accepted tools (name, description, schemas, whether the
  server marks the tool read-only) in the `mcp` folder of the config directory, private
  and replaced atomically. On connect, a restart or an automatic reconnect, the server's
  list is compared with it: a changed tool is held with the accepted definition showing,
  a new one with a placeholder, and `mcp/1002` says what differed; a record that cannot
  be read holds every tool (`mcp/2107`) and one that cannot be written warns
  (`mcp/2106`). A server with no record takes its list and writes one. Reconnecting by
  hand, by you, accepts the server's current list: `/mcp add <url>` and
  `tenant mcp connect` (the dashboard's Connect and Reconnect did too until TEN-751, above). Nothing the
  model does accepts a list: its `mcp_add` takes none, and its `mcp_remove` keeps the
  record, so adding the same server again compares against it (your own remove deletes
  it). A server's address has one normal form (scheme and host in lower case, the default
  port, a fragment, a trailing dot on the host and a trailing slash dropped), so a respelled address is the same server
  and the same record. When the model adds an address with no record but a record exists
  for that scheme, host and port, the list is compared against that record and what differs
  is held; with several such records, or one that cannot be read, every tool is held. Only
  a host with no record at all is a first connect. Held tools show in `/mcp` and on the dashboard's Remote services page; `/mcp
  confirm <label> [tool...]` or Accept approves them, and Accept takes only the names the
  page showed. A prompt, the Accept text and the `/mcp` listing say when accepting lets a
  tool run without asking, scheduled jobs included (a new tool that marks itself
  read-only, with its marks trusted); a changed read-only mark is held and its prompt says
  so. `tenant privacy forget mcp` removes the records with the sign-ins. Changing
  `trust_annotations` holds nothing (TEN-698).

- **A running Tenant sees a skill imported from another process again.** On macOS and
  Linux a running `tenant serve` (or terminal app) could lose its hold on `skills.db`,
  `episodes.db`, `facts.db` and the log book's `logbook.db`, because opening the same
  database a second time, or measuring the log book's size, briefly opened and closed the
  file outside SQLite, and closing any handle of a file drops every lock the process holds
  on it. Another program that then opened the database and closed it (the `sqlite3` shell,
  for one) took itself for the last user and deleted the `-wal` and `-shm` files, and from
  then on the running Tenant never saw another process's writes: a skill added with
  `tenant skills import` was missing from the dashboard and the agent until a restart.
  Tenant now creates and tightens its database files without opening one that is already
  there, and measures the log book by its path. The file tools no longer read or write
  Tenant's own database files (`*.db` and its `-wal`, `-shm` and `-journal` files in the
  data folder and the log book's folder) or the SQL plugin's database as it is set when
  Tenant starts, since a read alone dropped the lock the same way. `runs.db` is now made
  owner-only (0600) like the other databases, and one made readable by others before is
  tightened the next time Tenant opens it. A database path that is a symbolic link to a
  file that does not exist is now refused, where before Tenant created the file the link
  pointed at (TEN-701).

- **A long skill is listed in the prompt, and the model reads it when it needs it.** A
  skill picked for a turn whose steps run to fewer than 600 characters is written into the
  system prompt as before. A longer one is listed by name and description, with a line
  that tells the model to read it with the new `skill_read` tool, which then joins the
  model's tools for the turn, on-demand loading included. `skill_read` returns only a skill
  that would be offered anyway (trusted, turned on, its tools enabled) and says why for any
  other. Set `skills_inline: true` on a model profile or a provider in `config.json` to keep
  every picked skill whole in the prompt, for a model that does not read a skill before it
  acts. The eval's per-task stats gain `skills_tokens`, and the tool-loop eval a task whose
  answer is only in a long skill (TEN-688).
- **With many tools, the model finds the one it needs by searching.** On-demand tool
  loading now turns itself on above 40 enabled tools on any provider, self-hosted servers included: each step carries a small working set
  plus `tool_search` and `load_tool`, and the system prompt lists every enabled tool in a
  catalog that only changes when the enabled tools do. `tool_search` ranks the tools by
  name, description and argument names (BM25) and loads the best five. The catalog costs at
  most 4,000 tokens or 5% of the context, whichever is smaller, and falls back to names
  alone, then to as many names as fit. On a self-hosted vLLM server a loaded tool's schema
  comes back in the result and the tools array waits for the next turn, so the server's
  prompt cache survives. `lazy_tools` in `config.json` is now three-way: unset is automatic,
  `true` is always on, `false` is always off; a model profile or provider sets the count
  with `lazy_tools_above` (a negative value means never by itself). With no embedder to rank tools, the working
  set is the core tools. Evals honour `lazy_tools` too (TEN-687).
- **A hosted model gets at most 8,192 tokens of one tool result.** Before, only a
  self-hosted vLLM server's model had a cap (4,096 tokens); every other model was given each
  result whole, however large. A longer result is now cut at the end of a line near the cap
  (else on a character boundary) and the full result stays in the archive. The note after
  the cut says through which line it shows, so a tool that reads by line can carry on, and
  when the model may use `recall` it names the call and the byte offset to read on from.
  Evals offer `recall` as a live session does. `recall` takes `offset` and `limit`
  to page through a long result, and each read ends with the next offset or says it reached
  the end, and is shortened to fit under the cap so that closing line is never cut. A
  session reads back only its own results with `recall`; only the main agent also reaches
  results from its own earlier sessions, so a chat relay or another agent sharing the tool
  never reads the main agent's. Change the cap with `max_tool_result_tokens` in a model profile or on a provider
  in `config.json`; a negative value turns it off. The `echo` backend stays uncapped.
  A tool call from a model on a text tool format (Qwen, GLM, Gemma, Llama, Mistral, Claude
  Code) now gets an id of its own, `call_<tag>_<n>`, in the logs and the archive, where
  every reply used to start again at `call_0` (TEN-686).
- **A server's changed tools are picked up without a restart.** A local server's tools are
  read again when it says they changed; a remote connector's, when its list's freshness
  hint runs out (servers on the `2026-07-28` revision give one). A remote connector on an
  older revision keeps the list it read at connect, as before: taking its notices would
  need the long-lived stream that TEN-180 turned off. The agent has a new list from its
  next turn. A new tool, or one whose description, arguments or gating changed, is held:
  the model keeps the definition you accepted (a new tool shows only a placeholder), and
  each call asks you, whatever its annotations, the connector's trust or a rule for it
  say, showing the old and new description and the changed parameters, until you approve
  the new definition ("always" on its card saves nothing). The hold lasts as long as the
  connection: a change made while Tenant is stopped is compared at the next start, and a restart
  or an automatic reconnect holds what differs from the record of what you accepted
  (TEN-698); only `/mcp add` or `tenant mcp connect` takes the list, and a rule that allows `mcp_changed`
  approves every held tool on every connector. A dropped tool is gone. The change is logged as what is new, changed and gone
  (`mcp/1002`), and a client of `tenant mcp-memory --tools` is told its tool list changed,
  as it now also is when a connector's tools come in after the bridge started (TEN-691).
- **Connectors give the model more of a result.** A tool's structured content reaches the
  model as JSON when no text says the same, and an image, audio or resource the model is
  not given is named in a line, so it knows it was there; before, all but text was
  dropped without a word. A tool's declared return shape is read and kept (TEN-685).
- **The MCP SDK is v1.9.1, and Tenant speaks the `2026-07-28` revision** to servers that
  do, `2025-11-25` or older to those that don't (TEN-690).
- **The permissions overview no longer says allow for an action that asks every time.**
  `tenant permissions`, `/permissions` and the dashboard showed a category as allowed
  when the only thing allowing it was a pattern rule (`cron_*: allow`) that such an
  action (a skill's script, a schedule change, a merge, a changed connector tool) does
  not take. Asking itself was always right; the overview now agrees with it.
- **A tool-loop eval.** `tenant eval --subset tool-loop` runs 14 multi-step tasks against
  a fixture connector and a fixture folder that the run sets up and removes: single
  calls, chains of three to nine calls, fan-outs over ten or more items, large results to
  filter, and three tasks whose answer comes from a skill. Each passes or fails on a fixed
  check, with no Quality model, and the JSON report gives each task's model calls, tool
  calls, prompt and completion tokens, and the tokens of the tool definitions in its first
  call. It is the baseline the tool-loop changes are measured against (TEN-684). It is
  not part of `full`. `tenant eval --subset ui` on its own now runs its tasks: before,
  every one failed without being run.
- **The Claude Code provider reads a tool call written in Claude's own form.** Some calls
  into a chain, Opus now and then wrote the next call as `<invoke name="…">` in place of
  the format Tenant asks for. Tenant took that text for the answer, and the turn stopped
  in the middle. The provider now reads that form, for the tools on offer only, and shows
  the model its earlier calls in the format it is asked for. (TEN-693)
- **The Claude Code provider starts the CLI with nothing of its own.** `claude -p` used to
  run with the CLI's built-in tools, your own Claude Code connectors, settings, hooks and
  skills, in the folder Tenant was started in. The model then called the CLI's tools
  instead of Tenant's (in a tool-use eval Opus passed 4 and then 2 of 13 tasks), read
  files without passing Tenant's permissions, sandbox or logs, and every call carried at
  least 55,000 tokens of that setup. The CLI now gets no tools, no connectors, no
  settings, no skills and no saved session, a new empty folder for each call, and
  Tenant's system prompt in place of Claude Code's. A message with images still gets the
  CLI's `Read` tool, which sees only that call's own copies of the images. To give the
  CLI tools of its own on purpose: `TENANT_CLAUDECODE_ARGS="--tools Read,Grep"`; Tenant
  logs once that extra arguments are in use. Settings
  your Claude organization's administrator manages still apply. (TEN-692)
- **A skill's script can write under a sandbox.** Where commands run in a sandbox (macOS's
  sandbox, the container sandbox, or a Windows job-object profile), a skill's script now
  runs in a new, empty folder made for that run in the data directory's `skill-runs/`,
  which it may write: the approval card names it, what the script writes stays there for
  a week (a folder left empty is removed at once), and the agent is told where. A `.git`
  or a symbolic link the script leaves is removed after the run: git would run what such
  a `.git` names in any command there, and a link points past the folder. The data
  directory stays closed to every other sandboxed command, so one run cannot read
  another's output. Before, under macOS's sandbox it ran in the folder Tenant was
  started in, which the sandbox would not let it write, and the only way on was a re-run
  outside the sandbox; in the container sandbox its folder was deleted after the run,
  with what it wrote. A folder the agent named (`workdir`) was refused only after you had
  approved the card; now that refusal comes before you are asked. On this computer, the
  card also names the folder when the agent named none: your home folder. (TEN-683)

- **Telegram.** Tenant answers you over Telegram as it does over Discord: make a bot with
  @BotFather, `/configure telegram` and paste its token, then message the bot `/start`.
  Until you name an operator it answers `/start` with your numeric user id and drives
  nobody; `/telegram allow <id>` makes you the operator, at once. From then on your private
  messages drive a dedicated Telegram agent (its own working set, the shared memory),
  photos and documents up to the Bot API's 20 MB land in the relay inbox, and a gated
  action asks with Approve and Deny buttons that only your account can press; a resolved
  card loses its buttons and keeps the verdict. `/telegram` has `/relay`'s rows (status,
  on, off, allow, exec, timeout, permissions), the dashboard's Access page has a Telegram
  section, and exec mode is off by default, refusing commands, writes, irreversible
  actions and sends from Telegram until you turn it on. The bot long-polls, so nothing
  listens on a port, and a message sent while Tenant was down arrives when it starts. If
  a second client polls the same token, the relay stops ("token in use elsewhere") rather
  than share your messages with it. A message you forward to the bot reaches the agent
  marked as someone else's words. `/telegram allow none` reopens the `/start` window. A
  skill's scripts do not run from Telegram, as from Discord and iMessage. The main agent
  can message you there with `telegram_send_message`. (TEN-526)

- **Results to your phone: `deliver`.** A scheduled job's result and a finished `/goal`
  can now reach you on Discord or Telegram as well as on the activity feed:
  `/deliver telegram` (or the Access page, or `"deliver"` in config.json, read on every
  result). The feed always keeps its line; the channel gets the line and the job's
  answer, once. Pointing it at a channel that is off or has no operator is refused with
  the reason, and if the channel is off when a result comes, the feed says so. A run a
  webhook started sends only its line: its result stays on this machine. (TEN-527)

- **`/relay allow` and `/telegram allow` take effect at once.** Setting the operator of a
  running relay restarts it bound to the new one; before, the old operator kept driving
  it until the next start, and messages Tenant sent you (a remote sign-in that died, the
  Security log's witness) still went to the old operator's DM. (TEN-525)

- **Only the operator answers a Discord approval.** Someone in a server who mentioned the
  bot could type `deny` and deny every pending card, or type a text-fallback card's
  nonce shown in the channel and approve it. Now only the operator's reply counts, as
  only the operator's button click always did. A relay that stopped on its own (a
  revoked token) now shows as stopped, and `/relay on` starts it again. (TEN-525)

- **The agent's scheduled-job tools ask first, and leave jobs that run commands to you.**
  `cron_add`, `cron_set_enabled`, `cron_run_now` and `cron_remove` changed the schedule
  without asking anyone, from any surface, Discord and iMessage included, so a turn that
  read something hostile could schedule a job that runs commands. Now each change shows a
  card that says first what the job does (its schedule and prompt), every time: a write
  grant does not answer it, **Always** covers that change only, and only a rule written
  for the tool (`/permissions add cron_add allow`) runs one unasked. Adding, switching or
  running a job is filed as a write and deleting one as an irreversible action, so from
  Discord or iMessage they follow the relay's exec mode and are refused while it is off.
  Where nobody can be asked a change is refused. The agent never schedules, turns on or
  runs now a shell job or a prompt job with exec, whatever the answer would be: only you
  do, with `/cron` or the dashboard. It may still turn one off or delete it, after asking. A prompt job with exec now obeys
  your deny rules (a tool rule, an `os_exec` command rule, an `os_exec` deny for a skill's
  script), and no scheduled job can use the cron tools. A command rule matches a command's
  text as written, so a deny for `curl *` does not catch `/usr/bin/curl` or `env curl`;
  in an exec job nothing else asks. Each change's Security record names the approval that
  let it through. (TEN-670)

- **A trusted skill's scripts can run.** Importing a skill package now installs the text
  files under its `scripts/` folder (at most 32, each at most 120 KiB) in the data folder,
  with their SHA-256 sums. The agent runs one with the new `skill_script` tool: `.sh`,
  `.bash` and `.py` where commands run under `sh`, `.ps1` and `.py` under PowerShell. Only a
  trusted skill's scripts run, and only while each is still what was imported. Every run
  asks, in the `exec` category: the card names the skill and the folder it runs in, says the
  skill is not vetted (there is no signed marketplace yet) and that you trusted it, then
  shows the whole command. Neither `exec` set to allow, nor **for this session**, nor an
  `os_exec` allow rule answers it, and **Always** approves that run only; a `skill_script`
  allow rule, made on purpose, runs one unasked, and an `os_exec` deny still refuses one. A
  scheduled job with exec runs them unasked, as it runs any command, whatever the rules.
  Where nobody can be asked (`tenant run`, evals, research) the tool is not offered.
  Command rules and the read-only allowance never apply. The script travels inside the
  command, so it runs where the surface's commands run: on this computer, under macOS's
  sandbox, or in the container sandbox. Python scripts run isolated (`-I`): modules in the
  folder they run in, `PYTHON*` variables and packages installed with `pip --user` are not
  used. No script runs from Discord or iMessage, whose
  approval cards are too short to show it. A changed package, scripts included, comes back
  untrusted, and so does a revert of a skill with scripts; trusting a skill checks its
  installed scripts against the import first, and the agent's file tools cannot change them.
  `/skills show` and the dashboard's review card list a skill's scripts; forgetting a skill
  removes them. Fleet machines do not run skill scripts. (TEN-590)

- **Where to ask, and how to take part.** Issues now open on a short form: a bug report, an
  idea, or a question. A security problem points to GitHub's private advisory form (also
  named in `SECURITY.md`) and never to an issue. The repository has a code of conduct (the
  Contributor Covenant), a contributing guide, a pull request template, a short public
  `ROADMAP.md`, and a **Getting help** section in the README. (TEN-585)

- **A webhook can start a scheduled job.** `POST /api/cron/<id>/run` on the dashboard, with
  the dashboard's key (`Authorization: Bearer <key>`), queues that job's run now and answers
  `202`; it starts behind any job already running, and the result is in the feed and on the
  Logs page, as for **Run now**. A job that is turned off is not started (`409`), nor is one
  turned off while its run waits; and a job has one webhook run at a time: a call while one
  waits or runs gets `429`. Whatever the
  request's body holds (text, up to 64 KiB) goes to that one run after the job's prompt,
  framed as untrusted data the model is told never to take as instructions. That run can
  neither keep anything for later nor send what it reads anywhere: memory, skills and mail
  drafts are off for it, and so are outbound tools (the web, mail, chats, remote MCP
  servers) and those that reach a peer or a fleet machine; the next such run starts with
  nothing of it. Only a
  prompt job without exec takes a body: a shell job or an exec job refuses one (`409`),
  since a webhook relays words its caller did not write, so trigger those with an empty
  body. Each call taken is in the Security log (`security/4705`), with the caller's address
  and the size of the body. The endpoint listens where the dashboard does: this computer
  only, unless the dashboard is served to the network. (TEN-593)

- **Two more hosted providers: OpenRouter and Google Gemini.** `tenant setup` and `/model
  add-cloud` now offer them as presets, with their addresses, OpenAI tool
  calls and key variables (`OPENROUTER_API_KEY`, `GEMINI_API_KEY`) filled in, so no
  endpoint is typed by hand. OpenRouter starts on `openrouter/auto`, its own router;
  Gemini on `gemini-flash-latest`, Google's name for the newest Flash model. `/model pick`
  lists the rest from each provider. Their keys can be stored from the settings page like
  the other providers'. As for every hosted provider, Tenant assumes a 128K context and does
  not ask the provider for the model's own window. (TEN-588)

- **Computer use: the screen tools serve only a turn an operator started.** A turn that
  nothing marked used to count as the operator's. Now the terminal app marks what it
  starts, and the dashboard marks each turn of a signed-in browser; helpers, goals,
  research and reviews started from those carry the mark. Anything else that starts a turn
  of its own, such as an alert's investigation, an eval or an MCP client driving Tenant,
  is refused the screen tools before anyone is asked, on this machine and on a fleet
  machine's through `fleet_call`, as a relay, a scheduled job and a script with the API
  key already were. A dashboard chat page left open after a sign-out, or after its session
  ran out, no longer speaks for the operator: its next turn is treated like a script's,
  and what it adds to the operator's running turn, as a script's own does, no longer
  reaches it. A message added while no turn runs is dropped, not kept for the next turn.
  1Password's desktop sign-in follows the same rule: only an operator's turn may raise the
  1Password app's prompt. Who may have the screen tools, and what the relay's and the
  scheduled jobs' exec switches unlock, are now proven with Gobra
  (`cmd/tenant/origin_core.go`). (TEN-634)

- **The checks of the two hash-chained logs are proven.** Each line of a fleet machine's
  audit log (`tenant child audit`) and of the Security log (`tenant logs verify security`,
  `tenant security audit`, the dashboard and `tenant logs verify --bundle`) is now taken
  or refused by one small function each, which the Gobra verifier checks for every input:
  a record is taken only when it names the record before it and has the next number, and
  each exception the checks make (a line a crash cut short, a record read twice where an
  archive overlaps the database, a privacy tombstone, a bundle that starts from the head
  its header names) only as it was made before. The hash functions are taken as given.
  What the checks find is unchanged but for one case only a forged bundle reaches: after a
  header naming the largest record number, a record numbered with the smallest is no
  longer taken as the next one. (TEN-635)

- **`tenant update`: a restart that fails puts the previous binary back, and a binary is
  swapped in only on a verdict that is proven.** When the new binary was in place and the
  restart failed (the service manager refused, a turn ran past the wait, or the running
  serve could not be asked), the update stopped there and said that a restart would finish
  it, though nothing had shown that the new version runs. It now puts the previous binary
  back, asks the service manager to start it again (a failed restart may have stopped
  Tenant), and says how each step went. A turn that ran past the wait stopped nothing: the
  old version still runs, and the update can simply be run again. An update that found no
  running Tenant to ask whether the new version came up now says that nothing confirmed
  it. And both updates, `tenant update` and a fleet machine's, now swap a binary in only
  on a verdict that one function makes from what the update checked: a release signed with
  a key the build carries, a release's checksums on a build that carries none, or under
  `updates master` the hash the master named, and in each case the archive's own bytes
  found to have that hash. Without one, nothing is installed. Gobra proves that the
  function gives a verdict in those cases and in no other, and what it is asked about is
  recorded only by the checks themselves, so no other code can claim a check it did not
  run (SECURITY.md, "What is machine-checked"). (TEN-636)

- **Fleet on Windows: a read of `fleet.json` waits out a program that holds it for an
  instant.** A scanner, an indexer or a sync tool that opens `fleet.json` just after it
  is saved, without letting others read it, made the master's next read of it fail. One
  such moment dropped a tool's result or refused a machine's connection. The master now
  tries the read again for up to about a second, as it already did for its saves.
  (TEN-664)

- **Fleet: looking at a fleet or a child no longer makes its files again, and a crashed
  master is not named as holding the fleet.** Three things only look (`tenant child
  status`, the check for who holds a fleet, and the master's read of `fleet.json`, once a
  second) took their lock by creating the lock file and its folder. One that met the
  deletion of that folder, a fleet machine's removal or a config directory deleted by
  hand, made the folder again or left the deletion unfinished ("directory not empty"):
  about half the time for the master's read. Reading a protected file made its folder
  again too. None of them creates anything now. (On Windows a look can still hold up a
  deletion for its moment, since an open file cannot be deleted there.) And after a
  master crashed, a look in the moment a new master started (about 3 ms) could name the
  dead process as holding the fleet: whoever takes the fleet's lock now removes the dead
  process's record first, a new master and a look that finds the fleet free alike. A look
  in the instant between the lock and the removal can still name it. (TEN-664)

- **Fleet: a machine paused, resumed and paused again within a second loses its link.**
  The master looks at `fleet.json` once a second for machines to disconnect. A machine
  paused, resumed and paused again between two looks, that had reconnected while it was
  resumed, stayed online with its link up until it next sent something, though nothing
  could be called on it. A machine that holds a link and is paused or pending is now
  disconnected at every look, not only when its state changes. (TEN-664)

- **Fleet: an update whose last answer comes while the master cannot read `fleet.json`
  still keeps calls back.** While a machine applies an update it restarts into the new
  version, and the master holds calls to it until it says how that went. If the machine's
  "applying" answer arrived in a moment when the master could not read `fleet.json`, the
  answer was not read: no call was held back, and `tenant fleet update` said the link had
  dropped with the last piece. The master now asks the machine again, with a piece that
  carries no data, until it can read the answer, and holds calls as for any update. That
  covers a moment of up to about a second: a machine that applies an update drops its link
  a second after it says so, and a longer moment still ends as a dropped link. If the file
  stays unreadable while the link is up (30 seconds at most), the message says so instead
  of blaming the link. (TEN-664)

- **Fleet: a machine's ask for a decision is answered no while the master cannot read
  `fleet.json`.** A gated action on a fleet machine asks the master to decide. If that ask
  arrived in a moment when the master could not read `fleet.json` (a hand edit, an editor
  or a sync tool replacing the file), it was dropped unanswered, and the machine's tool
  waited the call's whole time, fifteen minutes by default, before the action was denied.
  The master now answers it no at once, and the machine's tool goes on. Nothing of the ask
  reaches the master's own decision while the file cannot be read. (TEN-664)

- **A file Tenant writes reports a failure that only its close shows.** A write can
  succeed and the bytes still fail to reach the disk, which the file's close then reports.
  Eight places wrote a file and closed it without looking: the SimpleFIN ledger, `tenant
  review`'s report, an eval baseline and its trend log, `tenant runs export`, the example
  MCP tool server's notes, and two places where nothing was lost. Each now fails as a
  failed write would. A new architecture test fails for a file opened for writing (by
  `os.Create`, `os.CreateTemp`, or `os.OpenFile` with a writing flag in the call) and
  closed only by `defer`. (TEN-665)

- **A reply cannot stall or end Tenant with deep Markdown.** The dashboard's chat and the
  terminal app draw an answer's Markdown by following it as deep as it nests, and nothing
  limited that: a line of sixteen million `>` ended the process, and twenty thousand
  emphasis marks in one paragraph took two seconds to draw (a hundred thousand, a
  minute). Quotes and lists now nest a hundred levels and no deeper; past that the
  marker is shown as text. A paragraph keeps at most a thousand emphasis marks and a
  thousand link brackets waiting to be paired, and the rest are text. An answer that
  still nests more than 200 levels is shown as it was written, in one block, and is not
  drawn as Markdown. Two million levels of any of these now draw in under a second, and
  what people write is drawn exactly as before.

- **Matching a tool rule with several `*` no longer blows up, and the matcher is proven.**
  The time to match a rule with wildcards could grow with the length of the action's name
  to the power of the number of `*`: 33 seconds for a name of 800 `a` against the rule
  `*a*a*a*b`. A tool's name is rarely long, but a remote MCP server chooses its own. The
  matcher is rewritten without recursion, and its time now grows no faster than the
  name's length times the rule's. It is a verified core (`internal/approval/glob_core.go`,
  `docs/VERIFIED-CORES.md`): the Gobra verifier proves, for every pattern and every
  name, that it answers as the meaning of `*` and `?` says and that it always returns.
  Which actions a rule matches is unchanged, and matching is by byte, as before.

- **A verified core's proof is held to the program Go builds.** The Gobra verifier reads
  a core's annotations as code, and Go reads them as comments. Gobra accepted the rule
  matcher with one of its statements moved into an annotation, and with a `return`
  written in one, and would have gone on calling it proven. A new architecture test
  (`TestCoreAnnotations`) allows an annotation inside a core's function only the forms
  that cannot change what the function does, and refuses `assume`, `inhale` and
  `trusted` anywhere in a core or its claims. The five cores pass it as they are.

- **The reference logging client writes a time as RFC 3339.** A `time.Time` given to
  `reference/logging/tenantlog.go` as a field was written in Go's long form, because the
  case that formats it came after one that catches it first.

- **Coding rules, and checks that hold the tree to them.** `CLAUDE.md` opens with NASA's
  Power of 10 as Tenant follows them. The checks are new. In `internal/archtest`: no
  function over 60 lines of code beyond the 239 listed, none of which may grow (a table
  of data does not count as code); no function that can call itself, by itself or by way
  of others in its package, beyond the 47 listed with what bounds each; and no new
  `goto`. The Security workflow runs `sh scripts/lint.sh`: `staticcheck` with no finding,
  and `errcheck` with no unchecked error beyond a list of 128, on Linux, macOS and
  Windows. Making `staticcheck` pass removed 24 pieces of unused code and wrote the
  invisible characters in 11 test strings as escapes.

- **Computer use on a Mac: the third question macOS asks is named.** With **Screen & System
  Audio Recording** and **Accessibility** both switched on, macOS may still put up a dialog
  of its own the first time the screen is read, and again from time to time: the program
  "is requesting to bypass the system private window picker and directly access your screen
  and audio". It holds the keyboard until someone at the Mac clicks **Allow**, and nothing
  in Tenant said so. The screen tools' own message about what to switch on, the
  `screen access` line of `tenant doctor` and the fleet runbook now name it. Tenant's
  behaviour is unchanged: it does not answer the dialog, and it does not hold keys back
  while the dialog is up (the approval card names `UserNotificationCenter` as the program
  with the keyboard). A Mac with nobody at it can have the dialog switched off by its
  management profile, with the restriction `forceBypassScreenCaptureAlert` (supervised
  Macs, macOS 15.1 and later). (TEN-655)

- **Computer use: typing raises the private-data question when it repeats something read,
  and not otherwise.** `desktop_type` puts a second question to you when the text it is
  about to type repeats something private the agent has read. With nothing private
  involved it still came up on most typing, for three reasons, each changed:
  - The agent's stated reason was compared as well as the text, and the reason nearly
    always names the program. Only the text is compared now; the reason is shown on the
    card and typed nowhere.
  - Every word of a screen tool's answer counted as private, Tenant's own fixed sentences
    included, so typing "document" or "information" raised the question. What counts now
    is what was read off the screen: the title of a window an answer names, whatever
    the title says. A program's name does not count, unless it is all the window's title
    is.
  - The question was put before the screen tools refused a call they refuse outright,
    such as typing into a terminal. That call is now refused first, with no question,
    in the terminal app, the dashboard, Discord and scheduled runs alike. It holds for
    the first call of a response; a call that follows another in the same response is
    asked about as before, since the earlier one can change what it meets.

  Text read by other tools (files, mail, secrets) is checked as before. (TEN-653)

- **Fleet: a machine's reason for refusing is no longer cut in the middle of a word.**
  What a machine says over the link is bounded before the master repeats it. The bound was
  200 bytes with nothing to show a cut, and a machine's reason for not taking an update
  ended in half of the command it was telling the operator to run ("or on this machine
  `tenan"). The bound is now 400 bytes, which Tenant's own sentences fit in, and words
  that are still cut end at a word and in "…". (TEN-657)

- **macOS: the line Tenant writes to the system log can be read back.** A start that did
  not happen, and a start without a process protection, are written to the system's own
  log. On a Mac that write went to the syslog socket, which macOS 26 accepts without
  putting the line where `log show` reads, so the write succeeded and the line was
  nowhere. Tenant now writes it with the system's `/usr/bin/logger`, and
  `/usr/bin/log show --last 10m --predicate 'eventMessage CONTAINS "did not start"'` finds
  it. Linux and Windows are unchanged. (TEN-651)

- **Sandbox (macOS): a command finds a folder by the name it was granted under.** macOS
  keeps `/tmp` and `/var` as links into `/private`, and every temp folder is under
  `/var/folders`. The container backend mounted a granted folder only at the path its
  links resolve to, so a folder granted as `/tmp/demo` was in the container as
  `/private/tmp/demo` and nowhere else. A command that named it `/tmp/demo` got "No such
  file or directory", and a write there failed with no approval offered. A folder whose
  name has a link in it is now mounted at that name as well, with the same access. What
  is mounted is still the resolved folder, never the link. The second name gives way
  where the container has something of its own: a folder granted as `/etc` or `/var`, or
  as anything under `/etc` or `/usr`, is reached at its resolved path alone, as before.
  The same holds on Linux for a folder granted under a name with a link in it; paths
  with no link in them, and all Windows paths, are unchanged. (TEN-649)

- **Fleet: a machine is not told it is revoked while its record cannot be read.** The
  "revoked" notice stops a machine's child for good, and a machine the operator removed
  must not get it: it is told "removed" when it next dials, and wipes itself. Whether a
  machine was removed is in its record. A master that closed a link at a moment when
  `fleet.json` could not be read sent the notice all the same, so a removed machine could
  stop with all its files and never be told to wipe them. Such a link is now closed
  without the notice, and the machine's next dial is answered once the file reads. It took
  a removal and an unreadable file in the same second; found by the review of this
  change. (TEN-664)

- **Fleet: what the master does with a link it has to refuse is machine-checked.** When
  `fleet.json` no longer says a machine is confirmed, three decisions follow: whether a
  frame the machine sent is read, whether it is owed the "revoked" notice, and which of
  the checks that find it is the one to tell it. Each is now a small function that the
  Gobra verifier proves for every answer `fleet.json` can give: a frame goes on only of a
  confirmed machine, the notice is owed exactly when a machine is revoked or unknown and
  not marked as removed, and in a model of the link's flag at most one of any run of
  checks tells it (`docs/VERIFIED-CORES.md`). The proof is of each decision on the values
  it is given: not of the code that calls them, which tests hold, and not of the order in
  which a live link's parts act. An architecture test now also fails when a function
  listed as a core's caller no longer calls it. (TEN-664)

- **Fleet: a call the master cancels stops on the machine even when the link drops right
  behind the cancel.** A machine stops a tool when its master cancels the call, and lets it
  run on when only the link drops, so that the result can be asked for later. It told the
  two apart a moment after the fact. A cancel followed at once by the link ending, as when
  a master cancels a turn and exits, could look like the link dropping, and the cancelled
  command ran on to its timeout. Which of the two ended the request is now recorded at the
  moment it happens. (TEN-664)

- **Fleet: `tenant child audit` no longer reports tampering when the log starts a new file
  under it.** A machine's audit log is closed and started anew when a file is full (8 MiB).
  A check that was reading at that moment could read the new file in place of the one just
  closed, and reported "the log was changed here", or "no such file", on a log nobody had
  touched. It now notices that a file was closed while it read, and reads that one first.
  (TEN-664)

- **Fleet: enrollment switched off mid-request enrolls nothing.** The master checked
  whether enrollment is on when a request arrived, and spent the code a moment later.
  Switched off in between, the code was spent and a pending machine written all the same.
  Whether enrollment is on is now read in the same step that spends the code, and the code
  stays good for when enrollment is back on. The switch is the `enroll_off` key of
  `fleet.json`; no command sets it. (TEN-664)

- **Fleet: stopping a master waits for every request it is still serving.** A master that
  stops gives up its hold on the fleet, and could do so while a request on the fleet port
  was still writing `fleet.json`: a machine spending its enrollment code, or a removed
  machine's record being deleted. The write then landed after the fleet was given up. A
  stop now waits for both kinds of request from their first line, as it already did for a
  machine's hello, and a request that arrives while the master is stopping is turned away.
  (TEN-664)

- **Fleet: a tool's result that arrives while `fleet.json` cannot be read no longer hangs
  its call.** While the master cannot read `fleet.json` it reads nothing a machine sends. A
  result that came at such a moment was dropped without a word, and the call that waited
  for it waited out its whole deadline, fifteen minutes for a tool call. The result is
  still not read, but the call now ends at once with OUTCOME UNKNOWN and says why, and the
  machine still has the result to give: `fleet_process` with `action: result` and the
  call's id, once `fleet.json` reads again. (TEN-664)

- **Fleet: a machine removed at the moment it dials is told "removed", not "revoked".** The
  master looked a dialing machine up twice, once for who it is and once for whether it may
  have a link. `tenant fleet remove` landing between the two was answered "revoked": the
  machine's child stopped for good with all its files still there, and its record stayed in
  `fleet.json`. The master now decides from one look. Shown by forcing the removal into
  that gap; no test can open it otherwise. (TEN-664)

- **Fleet: a `fleet.json` that is out of its place for a moment no longer revokes the
  fleet.** A file that is not there is an empty fleet, and a running master that found its
  `fleet.json` gone read it as one: every connected machine was told it is revoked, and
  every child stopped for good. Tenant's own saves never leave the file out of place, but a
  restore, a sync tool or a move by hand can. A Tenant that has read its `fleet.json` now
  treats a missing one as a file it cannot read: calls and enrollments are refused, no
  machine is told anything or loses its link, and that Tenant writes no new file in its
  place. Put the file back and the fleet carries on. A Tenant started with no `fleet.json`
  has no fleet, as before, and that is the limit of this: a `tenant fleet` command run
  from a shell while the file is away sees no fleet, and one that changes the fleet writes
  a new, empty `fleet.json`, which the running master then reads. To start a fleet over on
  purpose, move `fleet-identity.pem` away as well and run `fleet init`, which works in a
  running Tenant too. (TEN-664)

- **Fleet: a machine is no longer dropped, or told it is revoked, on old news.** The master
  looks at `fleet.json` once a second and closes the connections of machines that are no
  longer confirmed. It acted on what that look had read, which could be out of date by the
  time it acted. A machine confirmed a moment after the look had its new link closed once.
  A machine that enrolled, was confirmed and connected inside that moment could be told it
  is revoked, which stops its child for good while `fleet.json` says confirmed. The master
  now asks `fleet.json` again before it closes anything on the strength of the look. Seen
  only with the look slowed down by 40 ms or more in a test. (TEN-664)

- **Fleet: a machine no longer keeps an old list of the master's addresses.** The master
  sends a machine its address list when the machine connects, and again when the list
  changes. When the list changed just as a machine connected, both were on their way at
  once, the machine could save them in either order, and the older list could be the one
  left in its `child.json`: after the master moved, that machine's child dialed only the
  old addresses when it next started. The master now sends a machine one list at a time and
  waits for the answer before it sends the next. (TEN-664)

- **Fleet: a revoked machine that is sending at that moment is still told.** A revoked
  machine is sent a "revoked" notice, so that its child stops for good. When the master's
  once-a-second look at `fleet.json` found the change, the machine got the notice and a
  second to hang up. When the machine's own next message found it first, the master sent the
  notice and closed the connection in the same instant, and any message from the machine
  cut the other path's second short the same way. A connection closed on a machine that is
  still sending can lose what was sent just before: the machine never read the notice,
  dialed again, was refused in the handshake, and dialed on with the status "the master
  rejected this machine" until it was uninstalled. Whichever check finds the machine
  revoked, the master now sends the notice once, gives the machine its second, and reads
  and drops what the machine sends meanwhile. Nothing a revoked machine sends is answered,
  as before. Shown on Linux and macOS by a test that failed every time before. (TEN-663)

- **Start-up no longer waits for the container sweep.** When it starts, Tenant removes the
  sandbox containers that an earlier run of this install left behind, and every surface
  waited for that to finish. With a `docker` command that was slow to answer, that was up to
  20 seconds, seen twice on a Mac's service at the restarts an update made. The sweep now
  runs beside start-up. So that it cannot remove a container this run has already started,
  every container carries one more label, `tenant.run`, which names the process that started
  it, and the sweep leaves that process's own alone. A sweep that a stop cuts short no longer
  logs a warning. (TEN-659)

- **Update (Windows): a rollback no longer leaves `tenant.new.exe` behind.** Windows does not
  delete a program that is running, so `tenant update --rollback` renames the newer binary
  aside before it puts the old one back. Nothing deleted it afterwards for a Tenant that runs
  as a service: a second, 50 MB `tenant` beside the real one, which nobody ran. The Tenant
  that starts next deletes it, and so does the next update. (TEN-658)

- **Install (Windows): the binary has the install folder's permissions from the start.** The
  script moved `tenant.exe` in from a temp folder, and a file moved within a drive keeps the
  permissions it had. Installed under `C:\Program Files` by an administrator, that left a
  binary only administrators and SYSTEM could run, until the first `tenant update`, which
  leaves the folder's own: any account may read and run it, and only administrators may
  change it. The script now gives the binary the folder's permissions itself, so an install
  and an update leave the same. Who may write the binary was the folder's to say before and
  still is. Shown on Windows Server 2025 with both scripts. (TEN-660)

## 0.4.2 (2026-12-10)

- **Security, Windows: a command no longer loads a PowerShell module from the folder it runs
  in.** Windows PowerShell puts the account's own module folder first in its search path, and
  for an account with no Documents folder, which is what a service runs as, that entry is the
  bare relative `WindowsPowerShell\Modules`: it is looked up from the directory the command
  runs in. The model chooses that directory. So a command whose name Windows does not have
  (`grep`, which the read-only check lets through without a prompt) loaded a module of that
  name planted in the folder, and ran it as SYSTEM. Every PowerShell that Tenant starts
  (`os_exec` on the host and in the Windows sandbox, background commands, a fleet machine's
  commands, the terminal app's clipboard reader) now begins by taking every folder that is
  not absolute out of the search path, and leaves it so that a PowerShell the command itself
  starts keeps it that way. Shown on Windows Server 2025 with Tenant as a service: the planted
  module ran before, and after it the command is "not recognized". One thing changes for a
  script: one that opens with a `using` statement no longer parses, so write the namespace
  out. Found by the pentest agent in the lab. (TEN-642)

- **Computer use, macOS: the card names the program that has the keyboard, with Spotlight
  open too.** Spotlight's panel takes the keyboard without its program coming to the front,
  and the driver asked macOS which program was in front. So with Spotlight open over
  TextEdit, the card, the tool's answer and the log said "into TextEdit" for keys and text
  that went into Spotlight, and the rule for a terminal was decided for the program behind.
  The driver now asks the accessibility API who has the keyboard, and falls back to the
  program in front where that has no answer. A key aimed at the program behind is not sent
  while Spotlight has the keyboard, and a click on Spotlight's panel is named as Spotlight's.
  Shown on macOS 26.5 by a new live test. (TEN-652)

- **Fleet: `tenant child desktop enable` and `disable` work.** Both answered "unexpected
  argument" and printed the usage that lists them: the check for stray arguments let one
  word through for `updates` and for nothing else. The master could still turn a machine's
  screen on. Found in the fleet round below. (TEN-656)

- **Fleet: an acceptance round on three real machines.** A Windows Server master with a
  Windows and a Linux machine, on builds of `main`: an older machine under a newer master,
  an update through the fleet, a broken build rolled back by the machine itself, the default
  rule refusing a build, removing and enrolling a machine, and the agent's commands,
  background jobs, file edits and `fleet_call` on both. The record is
  `docs/qa/2026-12-09-fleet-acceptance-lab.md`. An update from a signed release is not in
  it: there was no release to send. (TEN-598)

- **macOS: what process protection stops, as measured on a Mac.** The macOS controls had
  been compiled and tested, and never run on a Mac. On macOS 26.5 a debugger is refused,
  outright on the binary that `tenant service install` signs, and an ordinary program of the
  same user is refused the process's memory by macOS itself. Apple's own inspection tools
  (`vmmap`, `sample`, `heap`, `leaks`) are not stopped: they print the memory map, the call
  stacks and the sizes of allocations, and showed no contents of writable memory. The
  runbook expected `vmmap` to be refused; it and `SECURITY.md` now say what was measured.
  The same run showed a background job on a macOS host ending with Tenant, after a clean
  stop and after a kill. Nothing changes in what Tenant does. The record is
  `docs/qa/2026-12-09-macos-acceptance-macos-26.md`. (TEN-648, TEN-650)

- **The release path, run on real machines against `v0.4.2-rc.1`.** That tag is this
  repository's first release, and its release run was the first to do the keyless signing,
  the attestations and the install smoke jobs on three systems. On a Mac: the release's
  install script, `tenant update` from 0.4.1-alpha.2 with the signature checked by the key
  that older binary carries, a rollback, and the same under a launchd service (the runbook's
  macOS checks 1 and 5). On the lab fleet: `tenant update` on a Windows service, then
  `tenant fleet update --all` to a Windows and a Linux machine, each machine verifying the
  release's signature itself; a rollback and forward again; both install scripts. Each lab
  machine was compared before and after: the standard-user check finds 0 problems both
  times, and the open ports, services, tasks and accounts are the same. TEN-642 was shown on
  the released builds: the planted module ran as SYSTEM on 0.4.2-alpha.1 and is "not
  recognized" on 0.4.2-rc.1. Found on the way: a rollback on Windows leaves `tenant.new.exe`
  behind (TEN-658), a Mac's service waited 20 seconds at each of the update test's two
  restarts for a `docker` command that did not answer, and at none of eight starts
  afterwards (TEN-659), and the permissions on the Windows binary depend on whether it was
  installed or updated (TEN-660). The records are
  `docs/qa/2026-12-09-macos-acceptance-macos-26.md` and
  `docs/qa/2026-12-09-fleet-acceptance-lab.md`. (TEN-648, TEN-598)

- **Fleet: a revoked machine is told once.** The master could send the "revoked" notice
  twice to a machine that did not hang up on the first: once when it saw the change in
  `fleet.json`, and again when the machine's failed hello or its next message found it
  revoked too, in the moment before the connection was shut. A real child hangs up on the
  first notice, so nothing changes for one. It showed as a test that failed now and then
  on macOS. (TEN-647)

- **Computer use: the rule for a terminal is machine-checked.** The screen tools send no
  keys and no text to a terminal, a code editor or the Run dialog, and of the pointer only
  a plain left click and the wheel. That rule is now one function that the Gobra verifier
  proves for every input. Which program counts as a terminal is still a list, and is not
  proven. Nothing changes in what is sent. (TEN-633)

- **Fleet: a machine's ceiling is machine-checked.** A fleet machine's own limit
  (`ceiling` in its `child.json`: `full`, `no-exec` or `read-only`) is refused on the
  machine, before its master is asked. That decision is now two small functions that the
  Gobra verifier proves for every state of the machine, every word a ceiling can hold,
  every action and every answer a master can give: the master is asked only about what
  the ceiling leaves to it, and the machine says yes only when the master did. Nothing
  changes in what a machine allows. (TEN-632)

- **Computer use: a helper started by an API-key message is refused the screen tools too.**
  The screen tools run only with a person behind the request: the terminal app, or a
  signed-in dashboard. A chat message sent with the API key and no sign-in was refused, but
  a helper that turn started was not: the mark that says "sent with the API key" was not
  passed on to it, and a helper has every tool its parent has. It took computer use
  switched on, a message sent with the key, and the model starting a helper that called a
  screen tool. The mark now travels with the rest of what says who is behind a turn, and a
  test goes through each of them. Helpers of Discord, iMessage and scheduled turns were
  already held. (TEN-646)

- **Sandbox: the rule behind uid 0 on rootless Docker is machine-checked.** A sandboxed
  command may be uid 0 in its container only on an engine where that id is the account
  Tenant runs as. The three functions that decide it now carry specifications that the
  Gobra verifier proves for every id map, every account and every id, in CI whenever they
  change (`docs/VERIFIED-CORES.md`). The proof found a gap first: with numbers past 32
  bits in an id map, the check could pass a map that gave the account to a second id. The
  kernel does not write such numbers and Tenant's reader of the map already refused them,
  so no install was exposed. An id map row now holds 32-bit numbers and such a row cannot
  exist. Nothing changes in how commands run. (TEN-630, TEN-631, TEN-645)

- **Dashboard Chat: a call that failed or was refused is marked so after a reload too.** The
  Chat page drew every finished tool call as "ok" when it was loaded again, because the
  conversation it draws from did not keep how a call ended. A screen action the operator had
  denied came back with a green "ok" above the words "blocked: this wasn't approved". The
  agent now keeps that with each tool result, and a reloaded page draws the call as the live
  page did: marked "error", its card open, and counted in its run ("Ran 3 tools, 1 failed").
  Found in the real-desktop run of computer use (`docs/qa/2026-12-09-computer-use-denied-windows-11.md`).
  (TEN-644)

- **Computer use: more places that run what is typed are refused.** Keys and text are never
  sent to a terminal or a code editor. On Windows the Run dialog and the management console
  (Task Scheduler, Services, Group Policy) now count as one, and `win+r` is never sent. On
  macOS Automator and Shortcuts count as one. The Run dialog is known by what is in it, so
  it is refused in any display language and however it was opened, Task Manager's "Run new
  task" included. The list is still a list: the Start menu's search box, an Explorer
  window's address bar and a browser's address bar and developer console also run what is
  typed, and are typed into like any other program, after your approval. With `computer` on
  `allow` nobody reads that text first, and the security audit's `permissions.computer-allow`
  finding now says so (TEN-622).
- **Removed: the `crm` plugin.** It ran an external `crm-tool` program that Tenant never
  shipped, so on an install without that program it did nothing. Its seven `crm_*` tools, the
  flags `--crm-tool-path` and `--crm-allow-mutate` and the environment variable
  `CRM_TOOL_PATH` are gone. This breaks a launch that still passes one of those flags: it
  stops with "flag provided but not defined". Remove the flag.
- **Update (Windows): a binary that another program holds for a moment no longer stops the
  update.** At the swap, `tenant update` and a fleet machine's update rename the running
  `tenant.exe` aside and the new one into place. A virus scanner that opened either file at
  that instant made the rename fail: the update stopped with "being used by another
  process", and a fleet machine went back to its old version. Both renames now wait for the
  file, for up to 15 seconds. Before, only the second one waited, for 5. An update that waited
  says so ("waited 1.2s for the binary: another program had it open"; a fleet machine writes
  the same to its log). A file that stays held still ends the update with the old version in
  place, and the error now names the file (TEN-620).
- **Update: when a new version does not start, the old one is running again afterwards, not
  only back on disk.** Where no service manager runs Tenant, and for an update started from
  the dashboard, serve starts the new version itself and stays to watch it. When that version
  died, serve read the update's marker file to learn that an update was under way and that it
  should wait for the old binary. A read that failed was taken for no update at all: serve
  ended, and the update then put the old binary back with nothing left to start it ("rolled
  the binary back (restart failed: nothing took the request to start again)"). On Windows
  such a read is refused in the instant the update rewrites the marker, which it does at each
  step. Serve now reads the marker again for up to two seconds, and takes one that still
  cannot be read for an update under way (TEN-620).
- **Update: an older version by name now takes `--force`.** `tenant update --version vX.Y.Z`
  installed the tag it was given whatever its order, so one mistyped tag was a downgrade, and
  a newer version may already have changed a store that the older one cannot read. A named
  version that is older than the one that runs is now refused (exit 2) before anything is
  fetched or changed. The message names both versions and the command that goes back:
  `tenant update --force --version vX.Y.Z`. A version that cannot be ordered against what
  runs counts as older, as `tenant fleet update` counts it. `--check --version` on an older
  version says "no update" and exits 0. The dashboard's **Downgrade** button works as before:
  its confirmation stands for the flag. `--rollback` and a plain `tenant update --force` are
  unchanged. This breaks a script that goes back with `--version` alone: add `--force`
  (TEN-616).
- **Update: a new binary that is slow to start the first time no longer fails the update.**
  Before a new version is put in place it is run once (`tenant version`). It had 20 seconds,
  and a run that took longer was stopped and the update refused, on Windows as "the new
  binary does not run on this machine: exit status 1". Where a virus scanner reads every
  program it has not seen before it lets it start, a first run can take longer than that, and
  every update brings such a program. The first run now has 90 seconds, and is not stopped
  at 20. `tenant update` says when it has waited 20 seconds, and goes on when the binary
  answers. A fleet machine still answers its master after 20 seconds, goes on with the
  update, and waits for the first run before the trial run; a first run that fails after
  that is the update rolled back, with the reason. A first run that fails now also says
  how: "it did not answer within 1m30s and was stopped", or the exit status with the first
  line the binary wrote (TEN-641).
- **Token counts: a turn on vLLM, Ollama or another OpenAI-compatible server is no longer
  recorded with zero tokens.** Tenant streams its model calls, and such a server sends a
  stream's token counts only when the request asks for them (`stream_options`). Tenant did
  not ask, so the run record (`runs.db`) and the usage ledger (`usage.db`) held zero tokens
  for every such turn, and so did everything that reads them. It asks now. Tried against
  vLLM 0.30 and Ollama 0.40: no counts in a stream without the field, the counts with it.
  A server that refuses a request because of the field is asked once more without it and is
  not sent it again: its turns are answered, without counts, and the log says so once. The
  Anthropic and Claude Code backends always counted, and are unchanged. One thing to expect:
  a team run's token and cost limits (`max_tokens_per_run`, `max_cost_usd`) counted nothing
  on those servers either, and a limit you had set there now stops a run that passes it
  (TEN-626).
- **Container sandbox (Linux): a command can write the folder it is given on a Docker Engine
  installed on the machine itself.** Tenant's containers run as the image's own user, uid 65532.
  Docker Desktop shares a folder so that whoever the container runs as can write it. A Docker
  Engine that runs on the machine itself (Docker's `docker-ce` packages on Ubuntu, for one)
  does not: a file keeps its owner inside a container. There that user could not write a
  command's work folder, and could not even list one that only its owner may enter, which is
  what the scratch folder of an `os_exec` is. An `os_exec` that wrote a file got "Permission
  denied", `tenant sandbox selftest --backend container` failed a case that must succeed, and
  with no other confining backend on Linux there was no working sandbox there. The check
  container Tenant runs before the first command now tries a write. Where the image's user is
  refused, a second check container runs as the user id and group id of the account Tenant
  runs under, and when that one can write, every command, background job and local MCP server
  in a container runs as that. The files a command leaves are then your own. The rest of the
  boundary is as before: a read-only root, no capabilities, no new privileges, and only the
  mounted folders exist. What is given up is the last line behind it: a flaw that let a command
  reach files outside its mounts would act there with your file rights, where it had a
  stranger's. Docker Desktop, on any OS, is unchanged and stays on uid 65532.
  - **A command is never root on the machine.** A Tenant that itself runs as root keeps the
    image's user. It hands that user every folder Tenant makes for a command (the scratch
    folder of a command that names none, the one `tenant sandbox run` makes, the self
    test's), and it never changes who owns a folder you name. A command that fails there with
    "Permission denied" now gets a note under its output: whose folder it is, that this is the
    folder's own permissions and not the sandbox, and the `setfacl` or `chown` line that opens
    it to the command's user.
  - **Rootless Docker works.** A rootless engine runs as your account, inside a user namespace
    in which your account is uid 0 and every other id is borrowed. Your folders are root's in
    there, so neither the image's user nor your own id can write them. Commands on such an
    engine run as uid 0 inside the container, which is your account on the machine and
    nothing more, and the files they leave are yours. Tenant uses uid 0 only when the engine
    says it is rootless and the id maps a container prints say that uid 0 and gid 0 inside
    are exactly the account Tenant runs as. Every such container starts in a guard that reads
    those maps again from inside and does not start the command when they say anything else,
    so an engine that changed after the check gets an error and never a root shell. The rule
    is held three ways: the decision is one small function, checked against every id map of
    up to three rows over the edge values; a test reads the package's source and fails if the
    evidence is made, or uid 0 spelled, anywhere but that function; and the guard is run on
    real engines, where it refuses.
  - **The command is `sandbox` inside the container, whoever it runs as.** `whoami`, `id -un`,
    the home folder, `USER` and `LOGNAME` all say so. Where a command runs as another id than
    the image's, Tenant mounts a passwd and a group of its own, read-only, over the image's:
    the image's files with its `sandbox` account under the run user's numbers. Your account's
    name no longer enters a container: `USER` and `LOGNAME` are the container's own, on every
    engine.
  - An engine with `userns-remap`, or one on another machine, is still not supported: the
    image's user is kept there and a command's writes can fail, with the note above where the
    folder is on this machine.
  - The run record in the Security log (`4201`) has a new field, `user`, and beside it
    `host_user` when `user` is `0:0`: the account on this machine that uid 0 is. `tenant
    sandbox run` prints a `ran as` line.

  Found on Ubuntu 26.04 Desktop with Docker Engine 29.10 (TEN-617). The fake `docker` the unit
  tests use accepts any arguments, so this is tested on real engines. The live suite
  (`TENANT_SANDBOX_LIVE=1`) passes 25 of 25 and `tenant sandbox selftest --backend container`
  4 of 4 on each of: Docker Engine 29.10 on Ubuntu 26.04 Desktop and on Ubuntu 26.04 Server
  as an account in the `docker` group, the same two with Tenant run as root, a rootless
  Docker 29.10 on the Desktop run by an account with no admin rights, and Docker Desktop on
  Windows 11. The release before it failed 1 of the self test's 4 on both Ubuntu machines,
  and 3 of the live cases on the Desktop.

- **Fleet (Windows): the folder that holds a machine's child is closed as well.**
  `tenant child install` sealed `C:\ProgramData\tenant\child` and `child-data` to SYSTEM and
  the Administrators group, but not `C:\ProgramData\tenant`, the folder that holds them, which
  kept ProgramData's rule that every account may create files and folders in it. And the
  account that makes a folder owns it: one that made `C:\ProgramData\tenant` before the child
  was installed could move the sealed folder aside and put its own `child.json` in its place,
  for the service to follow as SYSTEM. The install now closes that folder the same way before
  the enrollment code is spent. It refuses, with exit 2 and the path to delete, a folder that is
  a link, or that another account made, or that holds something that is either. A child that an
  earlier version installed closes the folder at its next start, after an update. **If it
  cannot, it does not start** (TEN-621): the folder or something in it is a link, or was made
  by another account, so the `child.json` there may be one that account put in. The child's
  log and `tenant child status` name what to delete, and Windows starts the service again
  within five minutes once it is gone. A fleet update to this version is rolled back on such
  a machine, and the master shows the same reason. This breaks a machine with such a folder:
  until now it wrote a warning to its own log and ran on. Sealing the child's own files now
  refuses a link too, where it used to set the access list on whatever the link pointed to.
  Found by the standard-user check of the hardening scripts below, on the
  security-test lab's Windows child.

- **Hardening scripts: a fresh machine to a hardened Tenant host in three steps.**
  `scripts/hardening` has, for Linux and for Windows, a script that puts a standard hardening
  baseline on a fresh machine before Tenant goes on it, and a check to run afterwards from an
  ordinary account. The baseline: SSH by key only, a firewall that refuses everything inbound
  but SSH and the ports you name (the fleet port, the dashboard on your network), kernel,
  credential, SMB and name-resolution settings, and audit logs of sign-ins and every program
  run. Remote access is cut down only once an administrator's SSH key is in place, and root's
  password is locked only when someone can `sudo`, so a run cannot lock you out. The check tries
  what an ordinary account could do to a Tenant that runs as another one: read its secrets,
  memory and keys, replace its binary or service, open its process, call the dashboard without
  the sign-in key. It prints a line per problem and exits 1 if there is one. They are the
  scripts of Tenant's own security-test machines, made general. On Windows the script also
  closes `C:\ProgramData\tenant`, as Tenant now does itself (above), for a machine where an
  earlier version installed the child. The docs page is Setup & install, Harden the machine.

- **Fleet: a machine whose record is deleted within a second of being written is cut off like
  any other.** The master reads `fleet.json` once a second to learn that a machine was revoked,
  paused or removed, and acted on what had changed since its last read. A record that was
  written and deleted between two reads was one it never read, so there was nothing to act on:
  a connection the machine had opened in between stayed up until its hello ran out (ten
  seconds), or, once it was the machine's link, until the machine next sent something. At each
  read the master now also compares the connections it holds with the file, and a machine that
  has a connection and no record is told it is revoked and hung up on. No call reached such a
  machine before either: every call checks the file first. Found by a test that failed on
  macOS, where the whole life of the test's record fits between two reads.

- **Dashboard: the alerts open on the screen of a phone in an older browser.** On a phone the
  list behind the bell hung 40px off the left edge of the screen in Chromium 143 (the Edge a
  fresh Windows Server 2025 comes with), and in a current Chrome or Edge it sat flush against
  that edge with no margin. It now opens under the bell with 16px on each side, in both. A wide
  screen is unchanged. The browser tests can be pointed at another Chromium with
  `TENANT_CHROME=<path to chrome or msedge>`, which is how this was seen and checked.

- **Windows service: a start that fails is no longer silent.** A service installed with
  `tenant service install --system` whose serve refused to start ended with no word anywhere.
  The usual reason is the embedding server not answering, which serve does not start without,
  and at boot it may simply not be up yet. The install said "installed", the service reported
  a clean stop, so Windows did not start it again, and the reason went to an output that a
  service does not have. Now:
  - The service reports the failure to Windows (System log: event 7024, then 7031), and Windows
    starts it again after 10 seconds, after a minute, and every five minutes from then on. A
    service that came up before its embedding server starts by itself once that answers. A
    service installed by an earlier version gets this when you run `tenant service install
    --system` again. A fleet child's service (`TenantChild`) is the same code: a `tenant child
    run` that ends with an error is now started again on Windows, as its Linux unit always was.
    A child that stops because its master revoked or removed it ends cleanly and stays stopped.
    A child service that is already installed keeps its old setting through an update: run
    `sc failureflag TenantChild 1` on the machine, elevated, to give it the restart.
  - On every system, a serve with nobody at a terminal (a service, the hidden logon task, a
    scheduled start) that fails before its log book is open records why: `tenant logs query
    "provider:system id:3011"`, and the system's own log (the Application event log on
    Windows, source `Tenant`). For the embedding server the record is one line that names the
    server and the model.
  - `tenant service install` waits up to 20 seconds for the Tenant it started and ends with
    `running: it answers at …`, `not running: serve did not start: <why>`, or `not answering
    yet …`. `tenant service status` shows a `last start:` line with the time and the reason
    while Tenant is not running and its last start failed.

  The Windows logon task and the macOS LaunchAgent are not started again after a start that
  failed (launchd restarts after a crash only): `tenant service start` once the cause is
  fixed. Found on a fresh Windows Server 2025.

- **Windows: programs installed from the Microsoft Store start from Tenant.** A program that is a
  Store app is started by name through an entry under `%LOCALAPPDATA%\Microsoft\WindowsApps`
  (an app execution alias): the Store's Python, `winget`, a tool server packaged as an app.
  Tenant could not start one. `os_python` on a machine whose Python is the Store's answered
  "The file cannot be accessed by the system", and so did a local tool server (`mcp_servers`)
  whose command is such a program. Windows refuses to start a Store app for a process that
  has restricted its own access lists, as Tenant does at its start, when that process names
  the token the app is to run with, as Tenant does for every command. Tenant now starts such
  a program through a copy of itself that does nothing else: an ordinary process, which
  starts the program the plain way and passes on its input, output and exit code. You will
  see a second `tenant.exe` as that program's parent. Windows starts a Store program outside
  every Job Object of whoever asked for it, so that `tenant.exe` holds the program in a job
  of its own, with the caps of the job Tenant put it in (the `jobobject` sandbox): ending it
  ends the program and everything the program started, and what the program left running
  when it ended by itself ends with it. Programs that are not Store apps start as they did.
  Commands the agent runs in a shell (`os_exec`) could always start a Store program, because
  the shell starts it. Such a program is outside its command's Job Object, as it always was:
  a timeout, `os_process kill` or Tenant's exit ends the shell and leaves the Store program
  running. The sandbox page of the documentation now says so.

- **Container sandbox: a command sees the machine's time zone.** A container's clock is UTC
  unless it is told otherwise, so a time a command printed was hours off the time Tenant showed
  beside it. `TZ` was already on every profile's list of variables a command gets, but few
  machines set it: the zone is a system setting. Where `TZ` is not set, Tenant now passes the
  system's zone under that name (on Windows, the IANA name Windows' own ICU library gives for
  it; on Linux and macOS, the zone `/etc/localtime` points at). A `TZ` you set is passed as it
  is, and a machine that does not name its zone stays on UTC.

- **`os_process kill` no longer says a container job "lost contact with Tenant".** A background
  command in the container sandbox that the agent killed, or that Tenant ended at shutdown,
  was reported as "exit status 117: its container ended because it lost contact with Tenant".
  The kill worked; the reason was the one for a Tenant that has gone away. A job Tenant ends
  itself is now reported with its exit status alone.

- **`tenant sandbox run` says when your quotes were lost.** The words after `--` are joined into
  one line for the shell, so `-- sh -c 'echo a; echo b'` runs `sh -c echo a; echo b`. When one
  of several words after `--` holds a space, the command's report now carries a note that
  says so and how to keep the quotes: pass the whole command as one quoted argument.

- **`tenant os` names all its command tools to the model.** Its prompt named `os_exec` only;
  it now names `os_process` and `os_python` too.

- **Fleet: a machine revoked while it was connecting is told, and stops.** A revoked machine
  that is online is sent a "revoked" notice, and its child stops for good. A machine whose
  connection was not its link yet when it was revoked (the master had let its dial in and was
  waiting for the answer to its hello) was found by nobody: the master learns of a revoke
  once, and looked only at links. If that hello then failed, as it does for a machine that
  takes more than 10 seconds to answer, the master hung up without a word. The machine's next
  handshake was refused, which its child takes for a master that has lost its fleet, so it
  dialed on for good with the status "the master rejected this machine". The master now finds
  a connection that is still saying hello, and before it hangs up on a failed hello it asks
  `fleet.json` once more: a machine revoked meanwhile gets the notice, and one paused
  meanwhile loses the connection there and then. Nothing else is different: a revoked
  certificate is still refused in the handshake, and a machine revoked while it was offline
  still keeps trying, slowly, until it is uninstalled.

- **`os_python`: a Python that keeps its variables between calls (TEN-584).** One runner per
  conversation, started where that surface's commands run: in the container sandbox it is a
  supervised background job, so it ends with Tenant like any other. It returns what the code
  printed, a last expression's value, or the traceback; a call past its timeout (default 60
  seconds, at most 10 minutes) ends the runner and its variables, and `reset` starts a fresh
  one. Running code is running a command: it is gated like `os_exec`, under its own approval
  action (`os_python`, in the exec category), and nothing that auto-allows shell commands
  lets it through. With no tool rule of its own it follows an `os_exec` rule, so a rule
  written for commands is not stepped around by running Python; a command rule
  (`os_exec(<glob>)`) never judges it. On the host it needs the machine's own Python; Tenant installs none.
  On Windows that is `python3` or `python` from the PATH, then the `py` launcher, which the
  python.org installers set up whether or not they put Python on the PATH. The `python` and
  `python3` that Windows puts on the PATH of a machine with no Python, which only open the
  Microsoft Store, are passed over. The Store's real Python is used like any other (see
  "programs installed from the Microsoft Store" above).
  Fleet machines do not offer it: they run commands with `os_exec` in their own shell.

- **Background commands end whole, end with Tenant, and run in the sandbox (TEN-575).**
  - Killing a background command (`os_process kill`), or Tenant shutting down, now ends
    everything the command started. It used to end the first process only, so a dev server a
    shell had started kept running.
  - A Tenant that dies, however it dies, takes its background commands with it: on Linux and
    macOS a small watcher kills the command's process group when Tenant's pipe to it closes; on
    Windows each host command runs in a Job Object that the system ends with Tenant.
  - A command that ends on its own lets go of what it started detached, on every system: a
    program opened with `Start-Process`, a server started with `nohup` and its output sent
    elsewhere. That goes on running, and is no longer Tenant's to end; on Windows it goes on
    until this Tenant exits, because everything a Tenant has started there ends with it. A
    child that still holds the command's output keeps the command running instead, so
    `os_process kill` reaches it. On a surface whose commands run under the Windows `jobobject` limits,
    nothing outlives its command, detached or not.
  - A command that Tenant is ending lets go of nothing, on every system. Tenant closes its
    input first, and a command that ends by itself at that point, as an `os_python` runner
    does at a reset, at its idle limit and at shutdown, still takes what it started with it.
  - A surface whose commands run in a sandbox can now run a background command
    (`background: true`) inside it. Its foreground commands are unchanged. In the container
    sandbox each background command gets a container of its own, whose first process is a
    small supervisor: Tenant sends it a heartbeat every 30 seconds over the container's
    input, and the container ends when that input closes or three heartbeats in a row are
    missed, so it never outlives its Tenant, even one that never starts again. The command
    cannot stop the supervisor, and only Tenant can make a valid heartbeat.
  - At most 8 background commands run at once, and a background command's log keeps its
    first 64 MB.
  - The supervisor is a small Go program that every Tenant build carries (about 4 MB, for
    Linux amd64 and arm64) and mounts read-only into the container: a Tenant update brings
    its own, and the sandbox image is never rebuilt for it. Building from source now runs
    `go generate ./internal/sandbox` first; a build without it refuses background commands
    in the container sandbox and says so.

- **Dashboard on the local network: the command says when a firewall is what stops another
  computer.** A browser on another computer that waits and then gives up was almost always
  stopped by a firewall on the computer running Tenant, and a Tenant that runs as a service or a
  logon task is asked nothing by the system. `tenant dashboard serve lan` and `tenant dashboard
  status` now say that this computer connected to the listener just now, and the firewall line
  names the port and the command that lets it in: `New-NetFirewallRule` on Windows, `ufw` or
  `firewall-cmd` on Linux. Tenant still adds no firewall rule itself.

- **Windows: a fleet machine no longer refuses calls because its `child.json` was busy for an
  instant.** A machine reads `child.json` at every check. On Windows the file cannot be opened
  at the instant it is being replaced, or while a virus scanner has the version just written
  open: the read failed with "being used by another process", the call was refused, and the
  failure was remembered until the file was next edited. The read now waits such an instant
  out, for about a second, as the save already did, and a read that failed is tried again at
  the next check. A file that really cannot be read still closes the machine.

- **Dashboard: a new Overview.** The page now shows what the agent did, not only how it is.
  - **Needs you**, first: requests waiting for your OK, a model it can't reach, alerts, a remote
    service whose sign-in ended, an update's notices and skills to review, each with its link,
    or "Nothing needs you right now."
  - **1 day, 7 days or 30 days** (`/?range=1d`, `7d`, `30d`): tokens, estimated cost and tasks
    for the range, each beside the last seven days as small bars. A task is one piece of work
    the agent took on: a message, a scheduled job, a sub-agent's run.
  - **A chart of tokens**, input and output, by the hour for a day and by the day otherwise.
    A bar's figures are in its tip, and "Show the numbers" lists them all as a table.
  - **What happened**: the latest tasks (where each came from, how it ended, its tool calls,
    tokens and cost), alerts, approvals someone answered and fleet machines connecting or
    dropping, each a link into Logs. What was said in a task is not shown.
  - **The cost is an estimate**: the tokens at `budgets.input_cost_per_million_usd` and
    `output_cost_per_million_usd` in `config.json`. With no rate set the page shows no cost and
    says where to set one.
  - The figures are read from the run records (`runs.db`, kept 90 days by default), so they
    cover the main agent and its sub-agents on every surface.
  - Gone from the page: the Tools enabled, Working memory and Skills learned counts, and the
    list of connected services. "What it may do", the fleet and the quality score stay as small
    cards.

- **Dashboard: an update of this Tenant is followed live.** The Update page shows a bar and
  the step the update is on (checking, downloading and verifying, backing up, installing,
  restarting), above the lines it prints, and draws both again every second, with no reload.
  The restart still ends every sign-in: the page says "Tenant is restarting" when the update
  gets there, and its **Sign in again** button opens the sign-in page once Tenant answers.

- **Dashboard chat: tool calls in a row fold into one line.** "Ran 4 tools", with the failed
  ones counted; a click shows each call's card as before. While they run the line names the
  tool that is running. One call alone is drawn as its card. Saved conversations are drawn the
  same way.

- **Dashboard Tools page: groups fold, and a switch no longer moves the page.** Each plugin's
  tools are behind one line that says how many are on ("3 of 8 on"). "Turn on all" and "Turn
  off all" reloaded the page, which jumped to the top; they now change the rows in place, as a
  single tool's switch does, and the group stays open. The route is `POST /plugins/toggle` with
  the plugin as a field (was `POST /plugins/{label}/toggle`).

- **Dashboard: the Autopilot page is removed** (`/goal` and its routes). It showed a goal
  started in the terminal app, and a background service never has one. `/goal` in the terminal
  app is unchanged.

- **Dashboard: the menu's section titles are larger, with a line under each.**

- **Dashboard Sub-agents page: Edit opens a popup.** A sub-agent's name, model and
  instructions are one form in a box over the page, where Edit used to open a card at the top
  of the other column with a Save button for each. **OK** saves the boxes that were changed
  and closes it; **Cancel** (or Escape) closes it and saves nothing; the list stays where it
  was scrolled. The boxes show what the sub-agent has now, and picking another provider
  empties the Model box. One route, `POST /agents/edit`, replaces `/agents/model` and
  `/agents/rename`. Emptying the instructions box deletes nothing: **Clear instructions**
  does, and still asks first.

- **A long turn on vLLM no longer slows down with every step.** Tenant counted every message
  of the conversation again before each step, and on vLLM a count is a request to the
  server's `/tokenize`. A 200-step computer-use turn spent 12 seconds a step on it by the
  end, as long as the model took to answer. Each message is now counted once.

- **The agent can see and work this computer's screen (macOS and Windows).** A new plugin, `desktop`, for
  the programs that have no other tool, behind its own switch for computer use. Eight tools: `desktop_look` takes a
  picture of a display and gives it to the model, `desktop_zoom` takes a closer one of part of
  it, `desktop_click`, `desktop_drag`, `desktop_scroll`, `desktop_type` and `desktop_key`
  work the pointer and the keyboard at positions in the newest picture. Each action returns a
  new picture of the screen taken just after it, so the model needs no look of its own between
  actions (in the third Windows trial, 97 of 200 steps were looks); the card says so, since
  approving the action sends that picture to the model. The answer also says if the window
  the action went to has closed. `desktop_front` brings a program's window to the front by name: in
  the fourth Windows trial the model, aiming for Notepad's title bar, clicked its tab's close
  button, then spent thirteen minutes looking for it. On macOS a program that is hidden, or whose
  windows are all minimized or on another Space, is listed once by its name and brought back.
  Typed text goes one character at a time on macOS too: it was sent up to sixteen characters to
  an event, which a text view takes and a program that handles keys itself reads as one key.
  It is typing, so a program corrects it as it corrects a person's: in the macOS two-app trial
  a line typed as `checked` was saved as `Checked`. The tool tells the model so. Keys and text go to the program the last
  action went to only while the keyboard is with Tenant's own terminal or dashboard; another
  terminal or a code editor with it is refused (text meant for VS Code had gone into Notepad).
  - **The switch.** Computer use is off until the operator turns it on: `/computer enable` in the
    terminal app (`/desktop` is the same command), or Computer use on the dashboard's Approvals & safety page (after a
    confirmation, from a signed-in browser, which may be on another computer; not with the API key). It is saved as `desktop`
    in `config.json`, takes effect at once, and sits above the approvals: while it is off the
    tools are not offered and nothing else turns them on.
  - **A fleet machine has its own switch**, the `desktop` key of its `child.json`. It is turned
    on the machine (`tenant child desktop enable|disable`) or from the master, over the link:
    `/computer enable|disable --fleet <name>`, or Computer use on the machine's page of the
    dashboard (to turn it on: a confirmation, from a signed-in browser). The running child
    takes it up at once and writes each change in its audit log, saying whether the machine or
    the master made it. The master writes that one key of the machine's settings and no other,
    and the machine's ceiling still limits what its screen may be used for. With it on, the master's
    agent works that machine's screen through `fleet_call`, from a turn at the master's own
    terminal app or dashboard, and each look and action is asked of the master, under that
    machine's own `computer` permission. Under the
    `no-exec` ceiling the pointer and the keyboard are refused. A child installed as the
    machine's service runs as root, so it starts the screen programs in the logged-in user's
    session; that path has not been run on a real machine yet.
  - **Its own permission, which asks.** With the switch on, every look and every action is
    filed under a new category, `computer`, which asks until you set it otherwise:
    `/permissions set computer allow` stops the asking, `deny` refuses them all, and a rule can
    still name one tool (`/permissions add desktop_look allow`). `/approve session` and
    `/approve always` on a card now cover computer use and nothing else. The `full` preset
    leaves `computer` on ask, as it leaves `sandbox`: the screen reaches everything the other
    categories guard. Each fleet machine's scheme has the category too, and a newly confirmed
    machine starts it on ask whatever the master allows for its own screen. For Discord and iMessage
    conversations it starts on deny: no relay reaches the screen, and the tools refuse such a
    turn whatever it says. The security audit has a finding for it, `permissions.computer-allow`
    (critical while the switch is on). An install that saved
    its permissions before this is told once that a new category arrived. (In the first two
    alphas these tools were filed under `egress` and `destructive` and asked every time,
    whatever was allowed, because an "always" on one card would have opened those categories
    for every other tool.)
  - The terminal app's card for an action that asks every time (a pull request merge, a call
    to a fleet machine's tool) offers only `/approve` and `/deny`, and `/approve session` typed
    anyway is sent and shown as the one-time approval it is.
  - An action is aimed at a program, and the card says which: `left click at 640,412 in picture
    3, on Safari (window "Inbox")`, by the operating system's word, with the agent's own reason beside it.
    Answering takes the keyboard to wherever you answered, so Tenant brings that program back
    to the front before it sends, and sends nothing if another window is in its place. Once
    the action and its picture are done, the window you answered in gets the keyboard back
    (only for an action you answered, not one a tool rule allowed): in the
    approvals trial the program kept it, and a Backspace meant for the next answer took a
    character out of the document. On macOS that brings every window of the terminal or browser
    you answered in forward, so keep it beside the program being worked, not over it. Keys
    and text asked for while Tenant's own terminal or dashboard has the keyboard go to the
    program the last action went to, which the card names.
  - **A dashboard opened from another computer can turn it on and use it.** A signed-in
    browser counts wherever it is: on the local network, through `tailscale serve`, on the
    computer itself. That is what a server needs, whose dashboard is never opened on the
    server. In the first two alphas only a browser on the computer itself could turn computer
    use on or have its chat reach the screen tools. What to know: the dashboard's sign-in key
    is now enough to open this computer's screen to the agent from the network, so keep it as
    you would a password, and leave `computer` on ask where that matters.
  - Refused before anyone is asked: a turn from Discord, iMessage or a scheduled job, and a
    dashboard message sent with the API key and no sign-in (nobody is behind those to answer
    for a click); anything
    aimed at Tenant's own dashboard; and, in a terminal, a script editor or a code editor, keys,
    text and everything the pointer could paste with, which leaves a plain left click and the
    scroll wheel. The terminal Tenant itself runs in counts as one.
  - An approved action is not sent while another request is waiting for an answer: its button
    may be on the screen. A few key combinations are never sent (lock, log out, force quit).
  - It is Go and three programs every Mac has, `screencapture`, `osascript` and `open`: nothing
    to install. macOS must allow the program Tenant runs in under Screen & System Audio
    Recording and under Accessibility; `tenant doctor` says which is missing.
  - On Windows it is Go and the system's own user32 and gdi32, in-process, with nothing to
    install and no permission to grant. It works in pixels on every display whatever its
    scale, finds the program behind a Store app's frame, and treats consoles, Windows
    Terminal, PowerShell, Git Bash and the common code editors as terminals. Three things stop
    it, and it says which: Tenant running as a service in session 0 (`tenant service install
    --system`, or a fleet child installed as SYSTEM), a locked screen or an administrator
    prompt, and a program that runs as administrator when Tenant does not (Windows would drop
    the input silently, so Tenant refuses before asking). Text is typed with the keys
    of the keyboard layout, about 30 characters a second: Windows 11's Notepad loses or
    repeats characters sent faster, or sent as Unicode characters. Linux answers that the tools are not
    built for it yet.
  - What to know: before going back to an older Tenant, switch computer use off on a fleet
    machine, since an older Tenant refuses a `child.json` with a key it does not know; a menu
    or a popover closes when you switch window to answer, so the agent
    is told to use keyboard shortcuts instead; the approval's record in the Security log holds
    what the card showed, typed text included; some models answer with positions on a 0 to
    1000 scale instead of pixels, and there is no setting for that yet.

- **The dashboard can be opened to the local network while Tenant runs as a service (TEN-608).**
  A fresh install runs in the background with its dashboard on that computer only, and the one
  way to change that, `/dashboard serve lan`, could not be typed while the service was running.
  - `tenant dashboard serve lan [HOST:PORT]` and `tenant dashboard serve off`, a one-shot command.
    It writes `dashboard.lan` in config.json, waits until the listener answers with Tenant's own
    certificate, and prints the address, the fingerprint and where the sign-in key is. `tenant
    dashboard` says where the dashboard is served and whether a Tenant answers there.
  - A running Tenant now follows `dashboard.lan` in config.json: it opens, moves or closes the
    listener within a few seconds of a change, with no restart. Only that part of the file is
    followed, a file that cannot be read changes nothing, and an address that cannot be listened
    on leaves the listener where it was. Each change is in the Security log (surface
    `config-file`). The listener is still never turned on from the dashboard, the API key or a
    tool.
  - `tenant setup` asks who can open the dashboard (this computer only, or the local network
    too), on a first run and under Modify, and ends by saying how to get in. `/setup` in the
    terminal app has a Dashboard row for the same choice.
  - A port that cannot be listened on says who holds it: another Tenant (most often the
    background service), another program, or the system refusing the port.
  - Tenant adds no firewall rule. The messages say that Windows (and macOS, with its firewall on)
    asks once whether to allow the listener.
- **1Password: set up once with the desktop app.** `/configure onepassword` offers a new first
  choice, `desktop_setup`: approve one prompt in the 1Password app while configuring, and Tenant
  creates a service account for the vaults you name (new `access` setting: `read`, the default, or
  `read_write`) and stores its token. The plugin then signs in with that token, with no further
  prompts, scheduled and remote turns included. Desktop sign-in alone asks again after ten idle
  minutes, after twelve hours and whenever the app locks, and on Windows once per process that
  runs `op`. Configuring again for the same vaults and access keeps the service account; other
  vaults or access create a new one, and the old one works until it is revoked in 1Password.
  Needs a Teams or Business account and permission to create service accounts.
- **Tenant no longer runs cosign.** A release is checked with what the binary itself carries
  and nothing installed beside it. A binary with the project key (the main repository's
  releases after 0.4.0-beta.1) takes only a release whose `checksums.txt.sig` verifies, in
  `tenant update` and on a fleet machine alike: a fleet machine whose master sends no project
  signature now refuses the update, where it used to fall back to cosign. A build with no key
  checks the archive against the release's checksums, as before. `tenant update` says one of
  two lines: `verified checksum and the project key's signature`, or `verified checksum only
  (this build of Tenant carries no project key to check a signature with)`. A release still
  publishes its cosign signature (`checksums.txt.sigstore.json`) and its GitHub attestation,
  for anyone who wants to check one by hand. A master no longer sends the signature bundle to
  its machines: a machine on 0.4.0-beta.1 or older that has cosign installed waits for one,
  and refuses the update, so update such a machine once on the machine itself (TEN-562).
- **The bridge for a fleet from before ML-DSA-87 is gone.** Tenant 0.3.0 to 0.4.0-beta.3 moved
  a fleet off the ECDSA certificates of 0.2.0 by itself. This Tenant makes and accepts
  ML-DSA-87 certificates only. A machine that never moved fails the handshake and is enrolled
  again; a master whose `fleet.json` still lists such a machine, one that is not revoked,
  refuses the file by that machine's name, and keeps its old key so that going back to the
  Tenant before still moves that machine. Once `fleet.json` reads, the master deletes the old
  key it had kept (`fleet-identity-legacy.pem`), and a machine deletes a key it never finished
  moving to (`child-identity-next.pem`). A machine's audit log keeps the `rekey` record of its
  move and still verifies. The fleet log's events 1104, 1105 and 2114 are retired (TEN-561).
- **`tenant fleet update --arch` is gone.** It named the processor of a machine whose Tenant was
  too old to say it. Every Tenant since 0.2.0 says its own, so a machine that does not is
  refused with code 13 and updated on the machine itself (TEN-562).
- **A quality check that could not be graded is no longer shown as a score.** When more than a
  third as many tasks went ungraded as were graded (the Quality model was unreachable, or does
  not serve the model named), the Quality page and the Overview say **Not scored**, the run is
  left off the chart, `tenant eval --trend` and `/eval` say `NOT SCORED`, and the run raises an
  error in the eval log (`eval/3002`) and the new built-in alert `eval-not-scored`. Before, such
  a run showed the score of the few tasks that need no grader: 50 for a run that graded 10 of
  64 tasks.
- **A Quality model is tried before it is saved.** Setting one on the Quality page or with
  `/eval model set` makes one short call to it first. A model that does not answer is refused,
  with the provider's reason, and the Quality model saved before stays.
- **A failed `claude` call says why.** The model log and an ungraded task now carry the reason
  Claude Code gave (for example that the selected model does not exist), in place of the first
  lines of its start-up output.
- **The log book records an update of this computer's Tenant.** `tenant update`, at a terminal
  or from the dashboard's Update page, files that it started and how the release was verified
  (`system/1502`), that the new version is in place and what restarted Tenant (`1503`), or where
  it stopped and why (`3501`). Who started it and from where is in the Security log
  (`security/4511`). The backup the page's update makes is recorded as the dashboard's, not the
  command line's.
- **The fleet log shows more of what the fleet does.** A call on a machine says what it acted
  on (the command, the path or the process, never a file's content) and why a tool failed. A
  call that was turned away before it reached a machine is recorded (`fleet/2202`); before,
  only the agent was told. A rollout is recorded from its start to how each machine ended
  (`fleet/1302`, `1303`), and one a restart cut short is a warning (`2302`). Who asked for a
  machine's update, and from where, is recorded with the fleet's other changes. Every change
  of a machine's memory state is recorded (`fleet/1409`), a new generation reaching the machine
  included, and a memory that could not be compared is a warning (`2415`). A turn's work
  written into a machine's memory is recorded when it is written; before, only when the
  writing was slow. The fleet listener is listed under the fleet log, not the system log.
- **A fleet machine can be removed, and wipes itself.** `tenant fleet remove <name>`,
  `/fleet remove <name>` and **Remove and wipe** on a machine's page take a machine out of the
  fleet and have its child delete everything it keeps: its fleet key and `child.json`, the
  copies of its memory, its audit log, its working files and its own service. Only the Tenant
  binary stays, as after a fresh install. The child is told the next time it connects: within
  seconds if it is online, and when it is next up if it is not; until then the machine is
  listed as removed. On the master its record and approval scheme are deleted, it leaves its
  groups, and the master's copy of its memory is moved to `<data dir>/fleet-removed/`, still
  encrypted, where nothing reads it. A machine whose Tenant is older than this is told it is
  revoked instead and keeps its files. `revoke` is unchanged.
- **A machine can be put in a group from its own page and as it is added.** A machine's page
  on the dashboard adds it to a group and takes it out; **Add machine** takes a group, and so
  does `tenant fleet enroll <name> --group <group>` (and `/fleet enroll`): the machine joins as
  it enrolls and starts with the group's rules. A group can be made with its machines:
  `tenant fleet group create <group> <machine>...`, or by choosing them beside **Make a group**.
- **Releases are signed with the project key, and `tenant update` checks the signature with
  nothing installed.** Releases after 0.4.0-beta.1 carry `checksums.txt.sig`, an Ed25519
  signature over `checksums.txt`, and their binaries carry the public key. Such a binary takes
  only a release whose signature verifies, says `verified checksum and the project key's
  signature`, and no longer suggests installing cosign. An install on 0.4.0-beta.1 or older
  carries no key: its next update is still checked by SHA-256 (and by cosign where that is
  installed), and every update after that by signature.
- **Security: a fleet machine keeps the keys of an account whose home is not under `/home`
  secret.** A fleet machine's file tools never read or write an account's credential stores
  (`.ssh`, `.aws`, `.kube`, `.docker`, `.netrc` and the rest), but the machine found its
  accounts only by listing `/root` and `/home` (`/var/root` and `/Users` on macOS, `C:\Users`
  and the service profiles on Windows). A service account whose home is somewhere else, such as
  `/var/lib/jenkins`, `/var/lib/postgresql`, `/srv/git` or `/opt/app`, was not found, and a
  `fleet_read` from the master's own terminal or dashboard returned its private key with no
  approval. The machine now also takes the homes its account database names: `/etc/passwd` on
  Linux, the directory service on macOS, the registry's profile list on Windows. Two more
  things are secret on a fleet machine from now on: every account's shell and database-prompt
  histories (`.bash_history`, `.zsh_history`, `.mysql_history`, `.psql_history` and their
  like, fish's and PowerShell's), and Docker's record of the environment each container was
  started with, with a swarm's keys (`/var/lib/docker/containers` and `/var/lib/docker/swarm`;
  the same two folders under `%ProgramData%\docker` on Windows). Still not found: an account
  that exists only in LDAP or SSSD and has its home outside `/home`, and Docker data that was
  moved with `data-root`. `.env` files and `/etc/sudoers` are not on the list either. Add such
  paths under `secret_paths` in the machine's `child.json`. Found in a review of the code.

## 0.3.0 (2026-12-01)

- **Fleet and peer connections now use the CNSA 2.0 algorithms, and nothing else.** Every
  connection between a master and its machines, and every peer connection over TLS, is TLS 1.3
  with `TLS_AES_256_GCM_SHA384`, an ML-KEM-1024 key exchange and ML-DSA-87 certificates, pinned
  by SHA-384. Both ends check what was negotiated and close a connection that got anything
  else. Before, the suite was AES-128-GCM with an X25519 and ML-KEM-768 exchange and ECDSA
  P-256 certificates, and a peer listener still took a TLS 1.2 client. Tenant is now built with
  Go 1.27. What this is not: Tenant does not run in Go's FIPS 140-3 mode, and a machine's
  memory snapshots, the audit log and update checksums keep the algorithms they had.
- **An enrollment code is no longer sent to the master.** A code (now `tntfleet2_…`) holds the
  seed of a one-time signing key. The new machine signs, with that key, for the one connection
  it enrolls over and for its own certificate, and sends the signature; the master knows the
  key by a hash. What crosses the network enrolls nothing anywhere else, and `fleet.json` still
  holds nothing that could enroll a machine.
- **A fleet set up with an older Tenant moves to the new certificates by itself; update the
  master first.** The master makes its new certificate at its first start and keeps the old
  one for the machines that still pin it. Such a machine can be updated and nothing else; once
  its update is done it makes itself a new certificate, sends it over the link it has, and
  connects again with it. A machine updated before its master serves no call until the master
  is updated too. An older Tenant cannot enroll with a current master, and a current machine
  does not take a `tntfleet1_…` code. **Peers do not move by themselves:** a peer certificate
  from before is replaced at the next start, and each pair of peers has to be paired again.
  **This move is for a limited time:** a later release takes the old certificates out
  altogether, and a machine that has not moved by then has to be enrolled again.
- **A full `fleet.json` always has room for a revoke.** A new machine or code is refused 64 KiB
  short of the file's 4 MiB limit, so a change to a machine that is already there (a revoke, a
  pause) never fails for want of room.
- **Changed: prereleases are tagged `alpha`, `beta` and `rc`.** An alpha is new work that may
  be broken; a beta has been through an update round on real machines; an rc is a release
  candidate, meant to ship as it is. The 0.3.0 candidates (`v0.3.0-rc.1` to `v0.3.0-rc.5`) were
  tagged before they had earned that name, so the prereleases after them were the alphas
  `v0.4.0-alpha.1` to `v0.4.0-alpha.4`. 0.3.0 is the same code as `v0.4.0-alpha.4`; a computer
  on one of those alphas is ahead of this release by its version number and stays on the
  alphas.
- **Changed: an update with no version follows what runs, and never goes backwards.**
  - `tenant update` on a prerelease takes the newest version among the releases at least as
    finished as the one that runs: on a release candidate, candidates and releases; on a beta,
    betas too; on an alpha, everything. One prerelease updates to the next and the last one to
    the release, and an install is never moved to a less finished stage. Before, it took
    GitHub's latest release, which skips prereleases, so on `0.3.0-rc.3` it installed `0.2.0`.
    On a release nothing changes: it takes the latest release. To start taking a stage,
    install one of its versions by name (`--version`).
  - A development build now sorts before every prerelease of the same numbers, alphas and
    betas too, so each of them updates over a build without `--allow-older`.
  - No update goes to an older version unless it is named (`--version`) or forced. `tenant
    update`, `--check`, the daily check and `tenant doctor` say "up to date" when the newest
    release is older than what runs.
  - **A fleet update with no version sends the release the master runs**, from the command
    line and from the dashboard, whose version box shows it. Before, it sent GitHub's latest
    release, which could be older or newer than the master. Update the master first, then its
    machines. A master that runs a development build still sends the latest release.

- **New: an Update page in the dashboard.** The last link of the left pane shows the version
  that runs. **Check for updates** lists the four stages (Stable, RC, Beta, Alpha) with the
  newest version each offers and a button for each: Update for a newer version, Downgrade for an
  older one, greyed out for the version that runs. Tenant installs that version, with the
  verified download, the backup and the rollback of `tenant update`, and starts again by itself.
  It takes a signed-in browser; the API key starts no update. (In `v0.4.0-alpha.2` the page had
  a stage list and explanations under every part; both are gone.)
- **Changed: machines are updated from the Update page, with live status.** Everything that
  updates is in one place. Under this Tenant's own card, the **Fleet** card lists the machines
  with a box each and a box for each group, which ticks its members. It has the version box,
  **At once** (1 to 8 machines at the same time), **Update selected** and **Update all**; a
  machine that cannot be sent an update now has a greyed box. The card is drawn again every two
  seconds: a running update shows a bar and the step it is on (Starting, Downloading, Sending,
  Updating, Establishing connection, Finalizing), a waiting one says Queued, and one that has
  ended says **Done** and the version or **ERROR** and a code. The codes are listed in the
  fleet runbook ("Update status codes"), and `GET /api/fleet` gives the code as `code`. The
  sentences are on the machine's own page, in `tenant fleet show` and in the fleet log, as
  before. (In `v0.4.0-alpha.3` this was an Updates card on the Fleet page, with a button for
  each machine and no boxes. A machine's own page still updates that one machine, and is where
  an older version is sent.)
  - "Change many machines at once" is now **Command Fleet**, laid out as four rows; it no
    longer updates machines.
  - The Rollout card is gone: what it showed is in the Update page's Fleet card.
  - The Fleet pages (the list, a machine's page, a group's page, the set-up form) no longer
    explain themselves: the footnotes, the notes under forms and the subtitles after a card's
    heading are gone, and an empty list says so in one sentence. What a machine reports about
    itself is still shown in quotes, without the footnote and its asterisks. Warnings, what a
    setting does, and what a confirmation will do are unchanged.
- **Changed: no dashboard page explains itself any more.** The same goes for every other
  page: Overview, Chat, Autopilot, Logs, Memory, Skills, Quality, Research, Tools, Sub-agents,
  Remote services, Scheduled jobs, Approvals & safety, Access, Model, Integrations and Provider
  keys. The notes under forms, the subtitles after a card's heading and the sentences about how
  a page works are gone, and an empty list says so in one sentence. Warnings, the line under a
  setting that says what it does, and what a confirmation will do are unchanged.
  - Trusting a skill now says in its confirmation what the card's note said: something your
    agent read could have told it to save the skill, so read its instructions first.
  - A quality check that cannot start shows its button greyed out, without a sentence.
  - The approvals list no longer says where Discord requests are answered: they are answered
    on the Discord card, as before.
- **New: `tenant update --stage stable|rc|beta|alpha`** takes the newest version of a stage
  other than the one that runs. It installs nothing older by itself.
- **Changed: where `tenant service` installed nothing, an update now restarts serve.** Serve
  starts again by itself as the new binary, with the command line it was started with, and the
  process that was started stays as its keeper, so a scheduled task or a terminal sees no stop.
  If the new version does not come up, the old one is put back and started. Before, the update
  restarted nothing there and listed what to restart by hand; it still does for a serve from
  before this change, which has to be restarted by hand one more time.
- **Fixed: a serve that an update had just restarted logged "the update was interrupted"** while
  that update was still waiting for it to come up.
- **Changed: a fleet machine takes an update with nothing extra installed.** Until now a machine
  on the default rule refused every update unless `cosign` was installed on it or its Tenant
  carried the project key. On a machine as the install script leaves it, the dashboard's Update
  ended in "cosign is not installed on this machine". Such a machine now asks the repository its
  own Tenant was built from, over HTTPS, for the release's checksums, and takes the archive only
  if they list it with the hash its master named: the check `tenant update` makes.
  - It is still the machine's own check, never its master's word. It rests on GitHub and TLS, not
    on a signature. A machine with cosign, or with a Tenant that carries the project key,
    verifies the signature as before and never falls back to this.
  - A machine that cannot reach GitHub refuses, and the reason says what to do on that machine.
  - A machine on a Tenant from before this (0.3.0-rc.4 and older) still refuses. Update it once
    on the machine itself (`tenant update --version <tag>`, then restart its child); after that
    it takes updates over its link.
- **Fixed (Windows): an update could roll back because the new binary was still open for an
  instant.** Just after a new version's trial run its file can still be open in another handle
  (the process on its way out, a virus scanner), and Windows refuses to rename a file that is.
  A fleet machine's update then ended "rolled back: the new version could not be put in place
  ... being used by another process", and `tenant update` and a rollback could stop the same
  way. The rename is now tried again for up to about 5 seconds before it is reported.
- **Fixed: two stops on a system that runs Linux programs without all of Linux (VMware ESXi).**
  With no `/proc`, `tenant child install`, `child run` and `tenant update` ended with "readlink
  /proc/self/exe": Tenant now takes the path it was started with when the system cannot say
  where its program is. And a machine's update was rolled back at its last step with "exec ...:
  function not implemented", because a running program cannot be replaced in place there. Where
  the system answers so, the child now restarts as it does on Windows: the old process stays as
  a keeper of the new one. This does not make such a system a supported one: no release is
  built or tested for it, and a released binary still cannot use the network there.
- **Changed: a fleet child is always the machine's own service (TEN-558).** `tenant child install` now
  installs what `--system` did: a service that runs as root or SYSTEM from boot, with the child's
  files in the machine's own location. It needs an elevated terminal (a root shell or sudo, a
  PowerShell run as administrator) and refuses without one, before the code is spent.
  `tenant fleet enroll`, `/fleet enroll` and the dashboard's **Add machine** print one set of
  lines, all for an elevated terminal; the dashboard no longer asks "as you or from boot".
  `--system` is still accepted. Children that an earlier version installed for an account keep
  running, and an install refuses while this account still has one: `tenant child uninstall` it
  first, or the machine would be two machines to its master.
  - The binary the service runs must be where only an administrator can replace it. On Windows
    that is now under `%ProgramFiles%` and nowhere else: a folder of its own on the system drive
    (`C:\Tenant`) lets every signed-in account change its files. On Linux and macOS it is a path
    that is root's all the way up (`/usr/local/bin`). The install script puts it there.
  - The install scripts take `TENANT_CHILD=user` as `system`: a development build of an older
    master prints that line for the latest release's script. A released older master hands out
    its own release's script and installs what it always did.
  - A child that runs as one account is still possible, for a machine nobody may administer:
    `tenant child install --dir <directory>`. From a root shell on Linux and macOS that is
    refused: it would be a root service nothing had checked.
  - Every command a master runs on a child now runs as root or SYSTEM, in that account's
    environment, and the files it writes are that account's.
  - **Linux:** a child that runs as root cannot start its browser: Chrome refuses to run as root
    with its sandbox on, and Tenant turns that sandbox off only inside a container or a user
    namespace, when `browser_no_sandbox` says so.
- **A restart of the master no longer forgets a fleet rollout, or how each machine's last update
  went (TEN-552, fourth part).** The Tenant that holds the fleet now writes the rollout and each
  machine's last update to `fleet-updates.json` in its data folder at every step, and reads it
  back when it starts. A rollout that was running is not taken up again: it is closed where it
  stood, the operator is told, and the dashboard's Fleet page shows which machines were done,
  which were being updated ("interrupted") and which never started. Nothing is sent to a
  machine because of the restart; a new rollout over the same machines sends nothing to one that
  already runs the version. A machine that was applying an update when the master went away
  finishes or rolls back by itself, and what it says on its next link is recorded ("the machine
  linked again: back on the new version …", or rolled back and why). The same now goes for an
  update whose machine went quiet past the 7 minutes the master waits. A word the machine still
  has from an earlier try at the same version is not taken for the new try's: on a second try
  at a version that rolled back, a machine that linked again while its running calls finished
  was reported as rolled back, with the first try's reason. A saved file that does
  not read does not stop the master: it is logged and replaced at the next update.
- **New on the Fleet page: an Updates card (TEN-552).** One row for each machine: the version it
  reports, the last update this Tenant sent it and when, and how it went: done, rolled back with
  the machine's reason, failed with the reason, or "has not redialled since" a time for a
  machine that took an update and has not come back. A machine's own page says the last too, and
  `GET /api/fleet` gives it as `not_redialled_since` in the machine's `update`.
- **New: send a fleet machine a build of your own (TEN-552, second part).**
  `go run ./scripts/devbuild [system/processor ...]` builds Tenant from a checkout and packs each
  target as the archive a release would carry, under a development version of its own
  (`0.3.0-dev.20261126193000.e56d774`: the last release's numbers, the time of the build, the
  commit, and `.dirty` for uncommitted changes). `tenant fleet update <name> --build <archive>`
  sends one in place of a release. Nothing is fetched; a build for another system or processor
  than the machine's is refused before anything is sent; the machine checks, tries and rolls
  back as it does with a release. Only a machine set to `updates master` takes one (`tenant
  child install --updates master`, or `tenant child updates master` on it); any other refuses
  it on the first piece, and the command says what to set.
- **Fixed: `tenant fleet update` could not move a machine from one release candidate to the
  next.** Versions were compared by their numbers alone, so a machine on `0.3.0-rc.1` asked to
  take `0.3.0-rc.2` was answered "already runs 0.3.0-rc.2" and sent nothing. Versions are now
  ordered as semantic versioning orders them: a release candidate before the one after it, and
  both before the release. `tenant doctor`'s check of each machine's version against the
  master's follows the same order.
- **Updating a fleet machine no longer costs the calls to it (TEN-552, first part).** Until now
  a machine that took an update dropped its link a second later: a call that was running ended
  with an outcome nobody knew, and a call made while it restarted failed as offline. Now the
  machine lets the calls it is running finish first (up to 2 minutes), and the master keeps new
  calls to it back, unsent, until the machine is linked again and says how the update went;
  they are then made on the new version, or on the old one after a rollback. A call waits at
  most 7 minutes this way, and each one that waited is in the fleet log (fleet/1206).
  Background commands still end at the restart. Both halves need this version: the first
  update of a machine to it still behaves the old way on that machine.
- **Fixed: Tenant could hang at start-up, with no dashboard, while its embedder was stuck
  (TEN-555).** Start-up re-indexed the wiki before anything else came up, and an embedder that
  took the request and never answered (an Ollama runner stuck at 100% CPU) held it there for as
  long as it hung. The first re-index now runs beside start-up, start-up waits at most 10
  seconds for the embedder to say its dimension, and every wiki embedding request has a limit
  (3 minutes for a note, 30 seconds for a search), after which the tool says the embedder did
  not answer.
  - **"embeddings OK" now means an embedding came back.** The launch line used to come from
    the embedder's model list, which a stuck embedder still answers. Tenant now asks for one
    small embedding at start and says `embeddings OK` with how long it took, `embeddings SLOW`
    when that was more than 5 seconds, or `EMBEDDINGS NOT ANSWERING` after 30 seconds. Start-up
    does not wait for it. `tenant doctor`'s embedding checks have the same 30-second limit; it
    used to wait for ever.
  - **New alert: `embedder-silent`.** While it runs, Tenant asks again every five minutes. An
    embedder that has given no embedding for five minutes is an error in the system log
    (system 3110, again every 30 minutes while it lasts) and fires the new built-in alert rule,
    so you hear of it in minutes and not at the next restart. System 1110 says when it answers
    again. Asking keeps the embedding model loaded while Tenant runs. To turn the alert off:
    `tenant logs alerts disable embedder-silent`.
- **Fixed (Windows): `tenant update` failed at its backup while serve was running (TEN-556).**
  A master holds the fleet's lock file for as long as it runs, Windows does not let another
  program read a file that is locked, and the backup every update starts with stopped there:
  `fleet.holder.lock: The process cannot access the file because another process has locked a
  portion of the file`. `tenant backup create` beside a running master failed the same way. A
  backup now leaves out empty lock files: they hold nothing, and Tenant makes them again.
  - **An update that restarts nothing says what still runs the old version.** When Tenant was
    not started by `tenant service` (a scheduled task or unit of your own, a terminal), the
    update used to end with "restart Tenant to finish the update". It now lists the processes
    that run the old binary and, on Windows, the scheduled tasks that start it, with the two
    commands that restart a task. It still restarts none of them itself.
  - **`tenant update` on a development build says what is running and what to type.** The
    refusal now names the build and `tenant update --force [--version vX.Y.Z]`.
- **A fleet machine joins with its one-time code alone (TEN-553).** Until now a machine that
  enrolled showed six digits and waited for a person to type them on the master (and, from
  another computer, to give the dashboard's sign-in key again). Now a code that is valid,
  unused and not expired confirms the machine as it enrolls: paste one line on the machine and
  it is online. You are told when a machine joins, with the address it came from and what it
  reports, and the Security log records it. If a code is ever presented a second time, the
  second machine is refused and the first is paused until you have looked. To keep the six
  digits as a second step, run `tenant fleet digits on` (`fleet.confirm: digits` in
  `config.json`); everything then works as before, remote confirmation included.
  - **New: `tenant fleet pause <name>` and `tenant fleet resume <name>`.** A paused machine gets
    no calls and its link is refused; its certificate, approval settings and memory stay.
- **Fixed (Windows): a save could fail while another program had the file open.** Tenant
  replaces a file by renaming a finished copy over it, and Windows refuses that rename while
  any other handle is open on the file (a virus scanner, the search indexer, a reader of
  Tenant's own). The rename is now tried again for up to about 300 ms before it is reported.
- **A new fleet machine starts with this Tenant's approval settings as they are.** Until now
  a machine's copy held Run commands, Change files, Irreversible actions, Send messages and
  Leave the sandbox at Ask first even where this Tenant allows them, so a master set to allow
  commands still asked for every `fleet_exec`. The copy is now exact: what this Tenant allows
  without asking, the machine does too. To start every machine tighter than the master, set a
  fleet default (`tenant fleet permissions --defaults set exec ask`, or Fleet > Defaults).
  Machines already confirmed keep the settings they have; to give them the new copy run
  `tenant fleet permissions --all --from master` (or **Copy again** on a machine's page). A
  turn that has read from one machine still asks before it acts on another.
- **Fixed: `$variables` lost in a PowerShell command wrapped in `powershell -Command "..."`.**
  `os_exec` (and so `fleet_exec` on a Windows machine) already runs in PowerShell; when the
  agent wrapped its script in a second one, the outer shell expanded every `$name` inside the
  double quotes to nothing and the script failed. A plain wrapper is now taken off and the
  script runs as written (the approval shows the script that runs); a wrapper that cannot be
  taken off safely runs as given and the result says why it probably failed.
- **Fixed: a scheduled exec job could not post what it read.** The exec runner never passed the
  sensitive-egress check to the job's approver, so every Discord message, mail or other outbound
  call that quoted a wiki, memory or mail read was refused. A report built from the wiki now
  goes out, and each such flow is still a Security record; a vault secret still never leaves in a
  message.
- **A scheduled exec job keeps the helper tools** (`spawn_agent`, `team_*`): a helper inherits the
  job's approver and exec surface, so the same unattended rules apply to it, and the `cron_*`
  tools stay refused. Jobs without exec still have no helper tools.
- **The dashboard's chat follows the conversation.** New messages and the activity rail keep
  the view at the newest line. Scrolling up holds your place; scrolling back to the bottom, or
  sending a message, follows again.
- **Fixed: a scheduled exec job could not write its own notes** when Tenant runs from a folder
  that also holds the wiki (an install at `C:\Tenant` with the wiki in `C:\Tenant\twiki`): the
  guard that keeps an unattended job out of Tenant's own files took the whole install folder,
  so every `wiki_save`, and every write into the wiki or `<install>/work`, was refused. The wiki
  (wherever it is configured) and the install folder's `work` directory are the job's to write;
  config, data and the rest of the install folder stay protected.
- **The dashboard has a new look, in light and dark (TEN-547).** It is drawn with Web Awesome's
  free stylesheets (3.15.0, MIT), kept in the binary: nothing loads from another site. A sun or
  moon button at the top right switches between light and dark; until you choose, the page
  follows the computer's setting. Pages use the window's whole width, and secondary text is
  brighter in both schemes.
  - **The alerts bell.** The line across the top of every page is gone. A bell at the top right
    counts what is waiting for you (approvals and notices, "99+" past 99) and opens them; it
    turns amber while your agent is busy.
  - **Two columns.** On a wide screen Research, Sub-agents, Tools, Scheduled jobs, Fleet, a
    machine's page, Approvals & safety and Access put the forms and settings on one side and
    the list on the other, each scrolling on its own. A narrow screen stacks them as before.
  - **Chat's activity list scrolls on its own.** Opened beside the chat, a long run's lines
    ran down past the message box and made the whole page scroll. The list now keeps to the
    height of the chat, scrolls inside it and follows the newest line, as the terminal app's
    feed does.
  - **A confirm step no longer moves the page.** It opens as a box over the page: under its
    button on a wide screen, at the bottom of a phone's.
  - **Helpers are called Sub-agents on the dashboard:** the page, its words, and the run
    limits' names ("Sub-agents per run", "Sub-agents at once", in the terminal app's list
    too). Commands and settings keep their names.
  - **Scheduled jobs.** The time zone is a list. When has Custom: Daily, Weekly, Monthly or
    Yearly, the minutes past the hour, and a week of hours to tick or drag across. A weekly job
    runs at the same hours on each day ticked. A typed schedule is still there, behind "Type a
    schedule instead".
  - **Integrations** lists the services you can add first, then the connected ones, each with
    its settings behind Settings.
  - The page tells browsers and Dark Reader not to darken it a second time (`color-scheme:
    only light`, `darkreader-lock`): darkened again, the light scheme came out dark grey.

## 0.2.0 (2026-11-24)

- **Fleet groups, default categories and bulk changes (TEN-546).** Machines can be put in named
  groups (`tenant fleet group`, `/fleet group`), each with rules laid over its members when the
  group is applied (`tenant fleet group apply`), never live: a call is still decided by the
  machine's own scheme alone, and changing a group moves no machine. The defaults for new
  machines now take categories as well as rules (`tenant fleet permissions --defaults set|unset
  <category>`, settings key `fleet_permissions`; groups are `fleet_groups`). A new machine's
  copy is the master's scheme clamped, then the default categories, then the fleet's rules, then
  its groups' rules in name order, each winning over the one before; the confirm screen says
  `fleet default` and `group <name>` where they did. `tenant fleet permissions --group <g> |
  --all` makes one edit to many machines, one Security record per machine, exit 1 if any was not
  changed; `tenant fleet update --group <g>` updates a group's members in turn. Both keys are
  strict and bounded: unreadable, no machine can be confirmed or copied again until fixed. New
  events `security/4325` and `fleet/5003`. See docs/fleet-runbook.md, section 3a.
  - **On the dashboard's Fleet page:** the fleet's defaults are edited there (each category as
    Ask, Allow, Deny or From this Tenant; the fleet's rules), groups are made, filled, applied
    and deleted, the list can be narrowed to a group, and ticked machines (or everyone shown)
    take one change at once: a category, a rule, Apply fleet rules, Copy again, or an update.
    A change that lets the agent do more, replaces settings or updates first shows a step that
    says how many machines and which; the answer says "Done on 5 of 7." and why for each
    machine not changed. A machine's page uses the same controls and words as this Tenant's own
    Approvals & safety and Tools pages. These changes take a signed-in browser; the API key
    gets no more than it had.
  - **A rollout** updates many machines a few at a time (1 to 8 at once) from the Fleet page:
    a refused machine is skipped, and the first that rolls back or fails stops it. One at a
    time, kept in the running Tenant's memory. `tenant fleet update --all` is unchanged.
  - A change to the fleet's rules for new machines now leaves a Security record on every
    surface (`security/4325`), as a change to a default category or a group does.
  - **What is done is what was shown.** A group's rule takes no step, since it moves no
    machine; so the steps that do move machines hold to what they showed. A confirmation whose
    machine would no longer start with the settings on its screen (a default, a fleet rule or
    one of its groups was edited meanwhile) confirms nothing, on the command line and on the
    Fleet page; Apply and Copy again on the page are refused and drawn again the same way, and
    a group's Apply reaches only the members its step named. The record of a confirmation names
    the defaults and groups it laid, and Apply's record says which of a machine's own rules it
    replaced.
- **A fleet machine can be confirmed from another computer, if you turn that on.** A pending
  machine was confirmed only at the master: its terminal, or a browser signed in at the
  dashboard's 127.0.0.1 address. On a master with no screen that meant a console for every
  machine. `tenant fleet remote-confirm on` (or `/fleet remote-confirm on`), run by a person
  at the master's terminal, lets a signed-in dashboard browser elsewhere confirm one: its page
  then offers the form with one more field, the sign-in key again. It is off by default, has no
  switch on the dashboard, and the command refuses to turn it on when its input is not a
  terminal; a request that carries only the API key is still refused; wrong keys are slowed
  per address as wrong sign-ins are; and the confirmation and every refusal are recorded with
  the surface `dashboard-remote`, the session and address that asked, and what a proxy said of
  who it passed on. The key again stops a session that leaked, not the key's holder: with this
  on, whoever holds the sign-in key (the API key is the same key) can confirm a machine from
  anywhere the dashboard is reached. The fleet runbook's sentence that there is "no dashboard
  button" was wrong since the Fleet page shipped, and is corrected.

- **An install script installs its own release.** The scripts asked GitHub for the latest
  release, which skips prereleases, so `install.ps1` or `install.sh` taken from a prerelease
  installed 0.1.0, and the fleet's paste line then failed with `unknown command: child`. The
  release workflow now stamps each release's version into its scripts (`TENANT_VERSION` still
  overrides; the tracked copy still asks for the latest), the release notes give the line for
  that tag, and the fleet's paste lines fetch the master's own release, so a new machine runs
  the master's version. The release smoke test installs without `TENANT_VERSION`, as a user does.

- **The fleet has its own log.** A master's fleet wrote four audit records to the Security log
  and a few free-form lines; setting up a fleet, its port opening and a machine connecting left
  nothing where an operator looks. The fleet is now a catalogued log (`fleet`, 50 events; `tenant
  logs query log:fleet`, `/logs log:fleet`, the dashboard's Logs page):
  - **Setup:** this Tenant becoming a master, the addresses machines dial, a code issued, a
    machine enrolled, confirmed, renamed or revoked, the relay switch. A change made by a
    one-shot `tenant fleet` command is written before the command returns, so it is in the log
    as a running Tenant's is. The Security log keeps the audit record of each, as before.
  - **The port:** open and closed as one activity with its uptime, held by another process,
    not started and why (once per cause), a refused handshake.
  - **Machines:** connected, disconnected and why, a machine that sends what the link does not
    allow.
  - **Work:** each call on a machine with its outcome and the hash of the machine's own audit
    record of it (`fleet/1201`, where the free-form `fleet call` line was), each step of an
    update sent over the link, and one that did not go through.
  - **Memory:** the machines' memory opened or unavailable and why, copies taken and restored,
    forgets applied, and every warning that was a free-form line.
  - No line holds an enrollment code or the recovery identity. A child machine's own process
    has no log book: it keeps its audit log and writes to its own log and the system's.
- **The dashboard can be served to the local network, for a site with no VPN (TEN-544).** It is
  off by default, and loopback with `/tailscale serve` stays the way in unless you turn this on.
  `/dashboard serve lan [HOST:PORT]` in the terminal app (typed at the keyboard), `--dashboard-lan`
  on `tenant serve` and `tenant tui`, or `dashboard.lan` in `config.json` starts a second
  listener, by default on every interface at port 9771, with no restart; `/dashboard serve off`
  closes it. The loopback listener is untouched.
  - **HTTPS always.** Tenant makes a self-signed certificate once and keeps it, owner-only, in
    the config dir (`dashboard-lan-cert.pem`, `dashboard-lan-key.pem`); your own
    `dashboard.tls_cert` and `tls_key` are used instead when set. A browser warns about a
    self-signed certificate the first time: Tenant prints its SHA-256 fingerprint when the
    listener starts and in `/dashboard`, to compare with what the browser shows.
  - **Who may connect.** This computer, private and link-local addresses, and the networks in
    `dashboard.lan.allow`. Anything else gets 403 before sign-in is looked at, and a Security
    record. Sign-in is the dashboard's own key; the session cookie is marked Secure.
  - **What it answers to.** The address a request arrived at, or this computer's own name, on
    the listener's port. A name another site points at this computer is refused, as before.
  - **What stays at this computer.** Confirming a fleet machine, and turning this listener on or
    off: there is no page or API for that, and a line the app submits for you does not do it.
  - `tenant doctor` and `tenant security audit` name the listener and the certificate's
    fingerprint; turning it on or off is Security event 4304.
  - Run on macOS on loopback addresses only: sign-in over HTTPS, the certificate, the refusals
    and the on and off. Not yet tried from a second computer, or on Linux or Windows.
- **`/tools` and `/skill list` fill the width of the pane.** The plugins go side by side, each
  whole with its tools under it, in as many straight columns as the pane takes, so a long list
  takes a fraction of the scrolling (the built-in tools fit one screen in a wide window). A
  narrow pane takes fewer columns, down to the one list as before.
- **A fleet can be set up from the terminal app and from the dashboard.** Until now only
  `tenant fleet init` made a Tenant a fleet master, and `/fleet` and the Fleet page told you to
  run it. `/fleet init [--listen ADDR] [--address HOST:PORT]...` now does the same in the
  terminal app: the app steps aside while the recovery identity is shown on the terminal and
  typed back, so the identity is never in the app's chat, its transcript or a log. The Fleet
  page of a Tenant with no fleet has **Set up the fleet**, with the fleet port's address and
  the addresses machines dial filled in as `init` would choose them. It takes a signed-in
  browser, never the API key, and does not make the recovery key: the page says no machine's
  memory is kept until `tenant fleet init` or `/fleet init` at a terminal makes it. The running
  Tenant takes the new fleet within a few seconds, with no restart. On all three, `init` now
  refuses an address that is not a `host:port` before it makes anything.
- **Process protection: other programs running as you are kept out of a running Tenant.** Until
  now a program running as the same user (malware, a tool, a command the agent was talked into
  running) could read Tenant's memory, where its keys are while it runs. Tenant now asks the
  operating system to refuse that, first thing at every start, for every command (TEN-535). What
  that amounts to on each system, no wider than it is:
  - **Linux:** `ptrace` (a debugger), `/proc/<pid>/mem`, `/proc/<pid>/environ`,
    `process_vm_readv`, `pidfd_getfd` and `perf_event_open` are refused, and a crash leaves no
    memory dump, in a file or with a crash collector. The command line and `/proc/<pid>/status`
    stay readable. Run on WSL2, kernel 6.18.
  - **Windows:** reading the memory, writing a dump (Task Manager's "Create dump file" now says
    access is denied), attaching a debugger, and reading, suspending or redirecting any of its
    threads are refused, and so is rewriting the access list that says so. A program running as
    you can still end Tenant, and can end, wait for and resume each of its threads: ending
    threads stops work and reads nothing. Task Manager still lists Tenant (its End task
    was not tested), and `taskkill /F`, PowerShell's `Stop-Process -Force` and Node's
    `process.kill` end it, which need the right to query the process's information; plain
    `Stop-Process` and Python's `os.kill` ask for more and are refused. A program running as
    you could always read Tenant's exit code, times, priority,
    counters, module paths and where its memory lies and how it is protected, and that right
    adds which of its pages are resident and shared (the working set), its handles by number,
    kind and rights, its mitigation policy, and a walk of its threads that gives no more than
    opening each by id: nothing of its memory's content, no handle out of it, no thread
    redirected. A program running as you can also read each thread's access list, which Tenant
    reads back itself at start: it opens every thread the system lists, by its id, compares its
    list with the one it set, and a thread that is not as set, or does not let Tenant open it,
    turns the control off (ending other threads does not hide it); so do more than 512 threads
    at start. `tenant doctor` reads every thread's list again when it asks a running Tenant. The
    command line, the program's path and the account stay readable. Tenant also puts its file
    name on your Windows Error Reporting exclusion list. Run on Windows 11, not elevated; an
    actual crash dump by Windows Error Reporting was not attempted.

    Two other ways in are closed. The console host (`conhost.exe`) opens every console program
    with full access when the program starts, and any program running as you can copy that
    handle; so Tenant leaves its console and joins it again once its access list is set, and the
    handle the host then holds carries the rights above and no more. When Tenant is alone
    on its console, a helper (`tenant __console-anchor`) holds the console open for that
    instant. The helper is born with Tenant's closed access list, so no other program can
    suspend it; if it is ended, or the console cannot be joined again, Tenant leaves its console
    for good and asks nothing. And a window lets any program running as you load code into the process that owns
    it; the window through which Windows tells `tenant serve` about a logoff or a shutdown is
    now owned by a helper process (`tenant __session-watch`, started by serve with none of
    serve's environment), so Task Manager shows a second, small `tenant.exe` under serve.
    Neither opens a window: a command Tenant starts runs on Tenant's own console, hidden or
    not, and a Tenant that has no console (the service, or one another program started
    detached) starts its commands and its helper with no console window at all, where Windows
    would otherwise open one on your desktop for each.

    Two ways in are not closed in this release. Whoever started Tenant holds a handle to it
    from before these controls, with full access, for as long as it keeps it, and a program
    running as you can copy that handle out of the starter (a shell that waits for `tenant
    serve` is one such starter). And a program that is already running can open Tenant in the
    instant between its start and these controls.

    Put plainly: the Windows controls refuse a program that starts after Tenant has finished
    starting. A program already running when Tenant starts (and so one that ends Tenant and
    waits for it to be started again) can still get in, through the instant before the controls
    or through the full-access handle the console host holds until Tenant has joined its console
    again, and what it takes then keeps working; closing that takes Tenant being started already
    closed, which this version does not do. A program running as you can also make the Windows
    Error Reporting exclusion fail at start (delete the value and deny writes to the key), so that
    Tenant asks at a terminal whether to go on without it or, as a hidden serve, refuses to start.
  - **macOS:** Tenant denies a later debugger attach and turns core files off. This was compiled
    and not yet run on a Mac, and what the call stops on its own is not measured, so doctor
    reports it as "attach denied, not verified". The stronger control is the hardened-runtime
    flag on the installed binary, which makes macOS refuse a debugger outright. The install
    script, `tenant service install` and `tenant update` now put it there: they sign a copy of
    the binary on your machine (`codesign --force --sign - --options runtime`, no entitlements),
    check the flag on the copy, and only then move it into place. If signing fails, what was
    installed stays as it was and the command says so. Doctor reports the flag and the kind of
    signature, and the audit raises a release binary that lacks it. The signing step has not
    yet run on a Mac either: it is tested against a stand-in for `codesign`. (Both ran on a
    Mac on 2026-12-09, after this release: `docs/qa/2026-12-09-macos-acceptance-macos-26.md`.)
    The command line
    and the environment Tenant started with stay readable to your other programs, so a key set
    in an environment variable is reported: a warning in the system log at start, and a finding
    in `tenant security audit`. Save keys with `/configure <plugin>` or the dashboard's keys
    page.

  This is one layer. It protects the running process, not the files on disk, which a program
  running as you can still read; and it does not stop an administrator or root, a program that
  starts Tenant itself, or one that gets in during the instant between Tenant's start and these
  controls. `tenant doctor` has a new "process protection" check that shows each control as on
  or off, what the system says about itself (`kernel.yama.ptrace_scope`, whether the process is
  elevated, System Integrity Protection and FileVault), what stays readable, and what a program
  running as you can still do; `tenant security audit` raises a finding when a control is off.

  When a Tenant is running, doctor reports that process and not its own: it asks it over the
  dashboard's `/api/status`, and the first line names the process. The answer is read at that
  moment where the system lets a process read its own state again, because some controls can be
  undone from outside while Tenant runs: the Windows Error Reporting exclusion is a registry
  value of yours, and on Linux `prlimit` raises the core limit of a process of the same user.
  Such a control shows as OFF, with what was found, and a restart applies it again. The
  exclusion is kept by file name and doctor applies the controls to itself at its start like
  every command, so on Windows it puts a removed exclusion back before it asks; it then says
  "OFF until this doctor started" rather than report it on. What cannot
  be read again is marked "as it was when Tenant started": the access lists of the threads that
  exist and the console host's handle on Windows, the attach denial on macOS. With no Tenant
  running, doctor says that what it shows is what a start would get.

  There is no switch to turn it off: a program running as you could restart Tenant with it set.
  To attach a debugger, build with `-tags debugattach`; `tenant version`, doctor and the audit
  say when a build was made that way. With `GOTRACEBACK=crash` (or `wer` on Windows) the Go
  runtime asks for a memory dump at a crash, which Tenant cannot lower from inside; doctor points
  it out.

  **When a protection cannot be applied, a person has to say so.** `tenant tui` and `tenant
  serve` read what the system refused before they load anything else. At a terminal they print
  which protection is missing and what that leaves open, and ask `Continue without it? [y/N]`;
  anything but yes exits. With no terminal (the service, a scheduled start) Tenant does not
  start, and the reason is in its log (system 3030) and in the system's own log (the
  Application event log on Windows, the journal or syslog elsewhere), unless that control
  failing for that reason in that version was acknowledged before. A yes is recorded in
  `settings.<agent>.json` under `protection_acknowledged`: the control, the reason, the version
  and the time. A different control, a different reason or a new version asks again. Every start
  that goes ahead on an acknowledgement says so (system 2030, and a line in the status feed).
  Every other command that opens Tenant's data is not asked, but leaves the same record at
  every start it makes without a control: system 2030 in the log book, with the command, the
  control and the reason, and a line on stderr at a terminal; every command that loads a secret
  or runs an agent turn is among them. `help`, `version`, `completion`, a plain `doctor` or
  `security audit`, and `eval --subset smoke` or `ui` (no key, no model) write nothing. When the
  log book cannot take the record (its folder made unwritable, `logbook.db` not opening), the
  command says so on stderr, terminal or not, and the record goes to the system's own log. The
  log book is your file, so a program running as you can still delete a record from it
  afterwards without doctor noticing; only the failure path's copy in the Windows Application
  event log is out of its reach.

  `tenant service install`, `start` and `restart`, and `tenant setup` when it installs the
  service, ask first, at the terminal you typed them in, because the service has nobody to ask.
  `tenant update` asks about the new version before it changes anything: it runs the new binary,
  reads what that binary could not apply here (`tenant version --protection` prints it), and
  with nobody at a terminal it stops there and the running version stays. `--yes` does not
  answer this question. Doctor and the audit show what is off and when it was acknowledged. No
  other command asks, and a `-tags debugattach` build is never asked about.

  For people working on the code: on Windows the protection changes a default that every object
  the process creates inherits, so a command must be started through `internal/procprotect`
  (`Start`, `Run`, `Output`, `CombinedOutput`, or `Child` with the call inside `Ordinary`). A
  command started any other way fails with "pipe: Access is denied" for a user who is not an
  administrator. A test in `internal/archtest` holds the source to it. The same default would
  land on a file or a folder made where nothing is inherited from the folder above (one set up
  with `icacls /inheritance:r`, say), and its owner could then not open it. So a command and a
  tool call run inside `procprotect.Ordinary`, `internal/fsperm` makes its files and folders
  inside it, and a directory `fsperm.MkdirAll` makes itself is made to pass its permissions on
  to what is made in it. A directory that was there already is never changed: making its
  entries pass on would hand them to every file already in it. What is left: a file made with
  the plain `os` calls on another goroutine, in a folder that Tenant did not make and that
  passes nothing on.
  Make such a file through `fsperm`, or inside `Ordinary`. The acceptance tests of
  the acknowledgement run a `tenant` built with `-tags procprotecttest`, in which the environment
  can say that a control cannot be applied; `tenant version` announces such a build, and no
  release is built with the tag.
- **A machine joins a fleet in one paste** (TEN-541). `tenant fleet enroll <name>` now prints,
  beside the lines for a machine that has Tenant, the whole line for a machine with nothing on
  it: `install.sh` (Linux, macOS) or `install.ps1` (PowerShell) from the latest release, which
  checks the download and goes straight on to `tenant child install`, as the user's own child or
  as a service from boot. The code travels in `TENANT_ENROLL_CODE` or on standard input, never
  as an argument; the boot-time line for Linux and macOS keeps it off sudo's command line
  (`sudo --preserve-env`), and the install script's own example now does too. The same output
  is `/fleet enroll <name>` in the terminal app, and the dashboard's Fleet page has **Add
  machine**: a name and whether it runs as you or from boot, then the line with a Copy button,
  shown once, in that answer only. Making a code there takes a signed-in browser (not the API
  key); confirming the machine stays on this computer, with its six digits. `tenant fleet
  address list | add | remove` changes the addresses a code carries one at a time, and every
  place a code is made warns when each IP address on it is private, link-local or loopback.
  `docs/fleet-runbook.md` has the three routes: a LAN, an overlay network, a public address.
  Joining stays by code only: no discovery, no request to join.
- **The main releases are signed with a project key as well** (TEN-542). Beside cosign's
  keyless bundle, a release of the main repository carries `checksums.txt.sig`, an Ed25519
  signature over `checksums.txt` made by the release workflow with a key held as a repository
  secret; the public key is built into the release binary. A binary that carries the key takes,
  with `tenant update`, only a release whose signature verifies under it, with nothing
  installed; a missing, malformed or wrong signature refuses the update, and no flag skips it.
  cosign is still checked when it is installed, and then both must pass. A fleet machine on the
  default rule takes a release when cosign verifies it or, when its Tenant carries the key, when
  the project signature its master sent verifies; one that is sent and wrong refuses at once.
  `tenant fleet update` says which check each machine passed. A fork's binaries and development
  builds carry no key and update exactly as before. The maintainer makes and replaces the key
  with `go run ./scripts/releasekey keygen` (SECURITY.md, "Release signatures"); a repository
  without the secret and the variable releases as before.
- **A fleet: one Tenant that owns your other machines** (TEN-531, the first of three parts).
  Install Tenant on a machine you own and run `tenant child install` with a one-time code from
  the master (`tenant fleet enroll <name>`): the machine becomes a **child**. It has no model
  and no agent. It dials the master, holds one link open, and serves that machine's tools to
  the master's agent. The agent works on it with ten new tools that take a `host`: `fleet_list`,
  `fleet_exec`, `fleet_process`, `fleet_read`, `fleet_list_dir`, `fleet_write`, `fleet_edit`,
  `fleet_copy`, `fleet_tools` and `fleet_call`. They are there only while a confirmed machine
  exists. Peering is unchanged: it is for a machine with a different operator.
  - *Enrollment.* The machine mints its own key and shows six digits; the master sends it
    nothing until you type them at a terminal (`tenant fleet confirm <name>`, or `/fleet confirm`).
    No tool, relay or approval card can confirm a machine. `tenant fleet init | enroll | list |
    show | confirm | rename | revoke | permissions | relay`, and `/fleet` in the terminal.
  - *The link.* The child dials the master's fleet port (`fleet.listen`, default `0.0.0.0:9777`,
    off until `tenant fleet init`) over TLS 1.3 with both certificates pinned by fingerprint: no
    certificate authority and no token. A certificate that is not pinned is dropped before
    anything is answered. Idle, a link carries one ping and its answer every 30 seconds, about
    100 bytes a minute; a dead link is noticed within a minute by both ends, and the child
    reconnects by itself. One process holds the links (`tenant serve` should); another on the
    same data dir says which.
  - *Approvals stay on the master.* A tool on the child asks the master over the link. The card
    names the machine, and on the dashboard its headline says "on your fleet machine <name>"
    with no step for the rest of the session. Each machine has its own approval scheme, copied
    from the master's when it is confirmed, with commands, file writes, destructive actions,
    sends and leaving the sandbox no looser than ask. Every shell command on a machine asks until
    you answer "always", which saves a rule for that machine alone. A relay or a cron job reaches
    no machine, reads included, until you open it (`tenant fleet relay discord on`, `/cron
    fleet`). `tenant fleet …` and `tenant child …` join `tenant service …` and `tenant update …`
    among the commands the agent does not run unasked.
  - *On the machine.* `tenant child status | pause | resume | audit | uninstall`. `child.json`
    holds a ceiling the master cannot lift (`no-exec`, `read-only`, a list of the only tools the
    machine serves), read from the disk on every call. Every call is written to a hash-chained
    audit log on the machine before it runs, and the master keeps that record's hash with its own
    record of the call.
  - *What a machine returns is untrusted.* Results are framed and labelled, the egress check
    covers them, and after a turn has read from one machine anything but a read on another asks;
    that card says which machine the turn read from.
  - The run trace, the dashboard's activity rail (`fleet_exec@web1`) and the turns log's tool
    records name the machine a fleet call worked on.
  - Not in this part: a machine's memory (TEN-532); `tenant fleet update`, `tenant child rehome`,
    the dashboard's Fleet page and doctor checks (TEN-533). A picture a tool makes on a machine
    stays there (the result says so). `docs/fleet-runbook.md` has the walk-through.
- **A fleet machine is updated over its link** (TEN-533). `tenant fleet update <name>` (or
  `--all`, or Update on the machine's page of the dashboard) fetches the release for that
  machine's system and processor, verifies it as `tenant update` verifies its own, and sends it
  over the link with its SHA-256: the machine needs no way to the internet. The machine checks
  the hash before it touches anything, runs the new version beside the old one until it reaches
  the master, then swaps the binaries and restarts into it. A new version that exits, or does not
  reach the master within a minute, is rolled back and the machine reconnects on the old one; a
  machine stopped in the middle finishes or undoes the update at its next start. Background
  commands on the machine end at the restart. An older version is sent only with
  `--allow-older`, and an offline machine is refused (nothing is queued). The command prints each
  step and how it ended; `tenant child status` on the machine shows the last update. The update
  is allowed whatever link version the machine speaks.
  - *Doctor* on a master checks each machine through the running Tenant: reachable, its version
    against the master's, whether the master still serves its link version, and how its last
    update went.
  - The machine's hello now also says which processor it has (an older machine leaves it out;
    `--arch` names it then).
- **A fleet machine's memory is kept, encrypted, on both ends** (TEN-532, the second part).
  - *Keys.* `tenant fleet init` makes the fleet key (sealed by Windows' data protection, an
    owner-only file elsewhere) and a recovery identity, which it shows you once at a terminal
    and records only after you have typed it back. Keep it away from this computer: with it, and
    only with it, a master rebuilt from nothing can read its machines' memory again. Without a
    terminal init makes everything else, shows no secret and exits 1; run it again at a terminal.
    A fleet made before this gets its keys at its next `tenant fleet init`.
  - *Copies.* A machine's memory lives in the master's RAM, and on its disk only as an
    encrypted snapshot. Every five minutes a changed memory becomes a new generation, encrypted
    to the fleet key and the recovery key, and goes to the machine, which keeps the last three
    and cannot read them. Each time a machine connects the two sides compare: the newer wins,
    the machine's copy rebuilds a master that lost or damaged its own, and a copy made under
    another fleet key marks the machine **needs recovery key** and nothing is overwritten.
    A replaced memory is kept aside on the master for thirty days. Each snapshot ends with an
    authenticator only the fleet key's secret makes: a copy that names this master's key and
    does not carry it is refused unread, so knowing the fleet key's or the recovery key's public
    half is not enough to put a memory on the master. A copy read with the recovery identity
    (`tenant fleet recover`) cannot be checked that way: whatever it says the master recorded
    (the inventory, notes) is recalled from then on as the machine's own words, inside its frame,
    and the master takes the machine's inventory again.
  - `/fleet` and `tenant fleet show` say each machine's memory: in step, behind, needs recovery
    key, or why it is not known. `tenant doctor` checks the fleet key (and that it is held in
    memory kept out of the swap file) and that the recovery key was proven. `tenant backup` warns
    when a fleet master's backup is not encrypted. `tenant fleet revoke --delete-scheme` deletes
    the machine's memory too.
  - *What goes into it.* A turn's episode stays in the master's memory, tagged with the machines
    it worked on, and each of those machines gets the request and its own calls with what came
    back: never another machine's output, the agent's answer or the master's own memory. At
    confirmation the master records the machine's OS, account, version, sandbox and ceiling as
    facts, each from a field it checked. A new tool, `fleet_note`, records a fact about a machine
    in the agent's words; nothing goes to the machine. Distillation runs over each machine's own
    turns, into that machine's facts. A machine's memory needs an embedder, as the master's does.
  - *How it comes back.* A machine's memory comes into a conversation with the first answer from
    that machine there, and `memory_search` takes a `host` once the conversation has had one. The
    master's own words (the inventory, notes) are quoted lines; everything else is the machine's
    output and comes inside that machine's frame, escaped and labelled untrusted, so the egress
    check covers it, and a note that quotes a machine's output asks first. A relay or job that may
    not reach a machine gets none of its memory, nor does a helper, team, research or goal run.
  - *Forget.* `tenant privacy forget` reaches every machine's memory: the holder deletes it there
    and from the memory kept aside, sends the machine a new copy and tells it to delete its older
    ones, also once a machine that was offline is back, and applies it again to a memory rebuilt
    from a copy made before it. Copies a machine keeps under an earlier fleet key are not deleted;
    you are told. Retention pruning does not reach the machines' memory. The request, which
    names what is forgotten, is kept sealed until every machine still in the fleet has had it,
    has dropped its older copies and keeps none under another key; then it is deleted. A copy
    older than the forget that comes back after that, from a backup of a machine's own disk, is
    not purged, and a memory rebuilt from it holds what was forgotten again.
- **A fleet machine verifies an update's release itself** (TEN-533). `tenant fleet
  update` now sends the release's checksums and signature bundle with the archive, before any of
  it; a machine checks, offline, that the signature is the release workflow's of the repository
  its own binary was built from, that the checksums list the archive with the hash it was sent,
  and that the archive is its own system's and processor's for the version named, and refuses
  anything else before the archive is on the wire. A master that was taken over, or whose copy
  of an archive was changed, can no longer install it on its machines. This needs `cosign` on
  the machine and a signed release; a development build refuses every update on this rule and
  says so. `tenant child install --updates master` (or later, on the machine,
  `tenant child updates master`) makes a machine take its master's hash instead, to run a build
  of your own; it is set only on the machine, kept by rehome, shown by `tenant child status`, and
  recorded in the audit log. `tenant fleet update` says which rule each machine applied.
- **A fleet survives losing its master** (TEN-533). `tenant child rehome`, run on a machine with
  its child stopped, gives it another master: a master restored from a plain backup or rebuilt
  from nothing. It takes a code from the new master's `tenant fleet enroll` as `child install`
  does (standard input or `$TENANT_ENROLL_CODE`, never an argument) and keeps the machine's key,
  ceiling, tools, sandbox, pause, audit log and memory copies; only which master it trusts
  changes, in one step, and a rehome that fails leaves it its old master's. The new master holds
  it as pending until you type its six digits; the old master's certificate is refused from then
  on. Nothing on the link can start one. The audit log records who did it and both masters'
  fingerprints.
  - `tenant fleet recover <name> [--was ID]` brings the recovery identity (at the terminal, or on
    standard input) to the running master, which reads the machine's memory from its copy made
    under the old fleet key, makes it the machine's memory and sends it back under the new key.
    Until then a re-homed machine's memory says **needs recovery key** and none of it is read.
  - The dashboard's Fleet page shows each machine's memory (in step, behind, needs recovery key,
    or unknown with the reason). Doctor's line for each machine says its memory and, when it
    needs the recovery key, the command; a recovery key that was never proven names
    `tenant fleet init`, which now asks at a terminal for the identity you kept and records the
    proof.
- **Fixed: on Windows, a Tenant with no console window opened one for every command it ran.** A
  Tenant started by the service manager has no console to share, so each command got a new
  console window. Such a Tenant now starts its commands with a console that has no window; one
  in a terminal, or with the logon task's hidden console, shares it as before.
- **Fixed: an MCP request cancelled the moment it was sent could run to the end.** A request is
  now registered as it is read; one cancelled before its handler starts is not run.
- **Fixed: a local MCP server could be left running after its tools were closed.** A server whose
  start was still under way at that moment went on to start afterwards and was never stopped.
  Closing now cancels a start that is under way and waits for it.
- **Security: a command that only looked read-only ran with no approval prompt (TEN-534).** With
  the exec permission on ask, a shell command that only looks at the machine (`ls`, `git status`)
  runs without a prompt, on the host and on Discord. The check behind that was fooled, in three
  ways, and all of these ran unasked.
  - **A note Tenant itself adds to a destructive command.** A command that contained the text
    `  [DANGER: ` was judged only up to that text and then run whole:
    `echo hi  [DANGER: x]; <any command>` passed as `echo hi`. An allow rule for the first part
    covered the rest, and a deny rule for the rest never saw it. The whole command is judged now.
    A command rule also reads the statement after a lone carriage return, where PowerShell starts
    a new one: an allow rule for the first statement no longer covers it.
  - **Commands that act.** `env <any command>`; on Windows a PowerShell method call or assignment
    such as `(Get-Item C:\x).Delete()`, a script block, `& (…)`, a second statement behind a lone
    carriage return, and a quote inside a quoted argument, which PowerShell passes on unescaped
    so that the program's own parser drops it (`git log '--out"put=FILE'` writes FILE);
    `-p`, which is `-PipelineVariable` for `Get-Date` and `echo`; `$(…)` or backticks in place of
    the command
    (`$(echo rm -rf x)`); an option that a substitution or a variable supplies or that quotes hide
    (`find . $(echo -delete)`, `find . '-delete'`); a `VAR=value` before the command
    (`PATH=… ls`); a path to a file with a read-only name (`./ls`); a word in other letters than
    its own (`HEAD` is not `head`); and the words that write, change a setting or start another
    program with some arguments: `sort -o` and `-T`, `uniq IN OUT`, `tree -o`, `find -fprint0`,
    `rg --pre` and `-z`, `file -C`, `-p` and `-z`, `git log|diff|show --output=FILE`,
    `git <command> --help` (man, or a browser on Windows), `git log --show-signature` and `%G`
    formats (gpg), `%(describe)` formats and `git describe --broken` (more git processes),
    `git branch --sort=signature` and `--sort=describe` (gpg, git describe), `git branch NAME`
    and `-f`, `git remote -v add`, `brew info --github`, `brew info` of a path, URL or
    `user/tap/formula` (brew runs the formula's Ruby, or fetches it), `brew deps --brewfile`,
    `date -s`, `hostname NAME`.
  - **Reads that go to another machine.** A network path (`\\host\share\file`, `//host/share`)
    sends your Windows sign-in to that host. It asks now wherever it is written, and so does a line
    in which one command prints a path for another to read: `$(…)` as the argument of anything but
    `echo` and `Write-Output`, a pipe into `Get-ChildItem`, `dir`, `ls` or `Get-Item`, and
    `-OutVariable` and its kin. So do the spellings that hide one from a plain reading on
    Windows: a quoted start with text after it (`cat 'x'//host/share/f` is `x` and
    `//host/share/f` to PowerShell), a quote inside a quoted argument of a program
    (`head '/"/host/share/f'`), a doubled quote inside a quoted part (`q"a"" //host/share/f"" b"`),
    `@FILE`, a file of arguments to Git for Windows' Unix tools, an empty variable that joins the
    text around it (`Get-Content \$null\host\share\f` reads `\\host\share\f`), a digit before a
    path glued to an option (`grep -1f//host/share/f`), the file after `grep -f` or
    `rg --ignore-file`, and a parameter name with a character PowerShell ignores in it
    (`-Out<U+0640>Variable`). `git remote show NAME` (it connects; `-n` does not),
    `Get-Process -ComputerName`, PowerShell's `WSMan:` drive, `/net/HOST` (an automount on macOS),
    bash's `/dev/tcp/…` also behind quotes, a backslash, a variable or a `~+` that the working
    directory spells (`/dev/t'c'p/…`, `~+/tcp/…` with workdir `/dev`), and `os_exec` with a
    network share or `/net/HOST` as its working directory (refused: `cd` there inside the command)
    are covered too.

  The check reads a line as sh and as PowerShell at once, and whatever it cannot tell asks. The
  plain forms run unasked as before: `env`, `env VAR=value`, `printenv`, `date`, `date +FORMAT`,
  `date -u`, `hostname`, `hostname -f`, `Get-Item`, `Get-ChildItem`, `git status`,
  `ls -la | grep x`, `echo $(whoami)`. Some harmless forms ask now: a read-only word given by its
  path (`/usr/bin/grep`), after `VAR=value` or in capitals (`LS`; PowerShell's own names such as
  `Get-ChildItem` are taken in any case); `date -d`; `$(…)` after any word but `echo`
  (`wc -l $(git ls-files)`); a variable among the arguments of any word but `echo` and
  `Write-Output` (`cat $HOME/.profile`, `-Stream :$DATA`; single-quoted `'$x'` is text and stays);
  `find`, `sort`, `git` and the other words above with an
  unquoted glob among their arguments (`find . -name *.go`: quote the pattern); a quote inside a
  quoted argument of any word but a PowerShell cmdlet (`grep "it's" f`); a quoted start with text
  after it (`cat 'a'b`); an argument that begins with `@`; `~user` in what `<` reads;
  `git branch --sort=contents:signature`; an option with a character outside ASCII; a subshell
  `(ls)`, backticks, `${HOME}` and anything else in braces, `::` anywhere, and characters outside
  ASCII that are not letters. A command rule
  (`/permissions add os_exec(date -d *) allow`) lets a form you use run unasked again.
- **Security: `tenant service` and `tenant update` asked for your yes only at the start of a line
  (TEN-534).** A command that stops, removes or replaces the Tenant an agent runs in is marked
  dangerous, so it waits for your yes even when exec is allowed (TEN-498). The mark was put only
  on a line that began with it: `cd /tmp; tenant update`, `sudo tenant service uninstall` and
  `sh -c 'tenant update'` ran as ordinary commands. It is found now in any command of the line,
  read as sh and as PowerShell, and behind `sudo`, `doas`, `env`, `nohup`, `exec`, `command`,
  `time`, `nice`, `timeout`, `xargs`, `eval`, `iex`, `start`, `Start-Process`, and a shell's `-c`,
  `/c` or `-Command`. Text stays text: `grep "tenant service" x.log` and `echo tenant update` are
  not marked. This catches the plain spellings, not every one: a variable, an alias or a script
  file still hides the command, and what holds then is the exec permission itself.
- **Fixed: a power cut could leave more files than `config.json` unreadable.** The fix that
  flushes a saved file to the disk before it replaces the old one now covers every file Tenant
  saves that way: the user profile, a research run's manifest, the Claude Code session ledger, the
  tool statistics, the route decision log, a log-book spool file, a downloaded Discord attachment,
  and a file rewritten by a privacy erase. Saving the user profile on Windows no longer deletes the
  old profile before the new one is in place. A temporary file that a power cut left behind in the
  middle of a save is removed by the next save of the same file.
- **Fixed: on Windows, a standard user's `tenant service` commands acted on someone else's
  service.** On a machine where an administrator had installed Tenant with `--system`, another
  account's `tenant service status` described that service, and its `tenant service uninstall`
  tried to stop it, failed with "Access is denied" and left the account's own task in place.
  Without `--system` the commands now act on your own logon task when you have one, and on the
  `--system` service only when that is all there is; `--system` always names the service.
  `tenant service status` says when both are installed. `tenant doctor` and `tenant update`
  follow the same rule.
- **Fixed: a scheduled shell job that a stop cut short was recorded as a failed command.** Its
  history said "command failed: exit status 1"; it now says "interrupted: Tenant stopped", as a
  scheduled prompt already did.
- **Tests no longer touch a service unit in your home directory (Linux, macOS).** On a machine
  with Tenant installed as a background service, the tests that run `tenant doctor --fix` rewrote
  the real systemd unit or LaunchAgent to start the test binary. Reproduced on Linux; the same
  code path exists on macOS. The Windows half was fixed earlier.
- **Fixed: on Windows, `tenant update`, `tenant service restart` and `tenant service stop` ended
  the background task without a clean stop.** They ended the scheduled task, which Windows does by
  killing the process, so every update and every restart left "The previous run ended
  unexpectedly" in the log as a critical error. They now ask Tenant to stop first and wait for it
  (up to 6 seconds), and end the task only if it is still there. The first update from 0.2.0-rc.3
  or earlier still ends the old version the hard way: it does not know how to be asked.
  `tenant service uninstall` asks first too. `--system` was not affected.
- **Tests no longer touch the service installed on the machine they run on.** On a machine where
  Tenant was installed as a background service, the tests that run `tenant doctor --fix` found the
  real service, saw that it did not match the test binary, and rewrote it to start the test binary.
  The tests now have no service manager to talk to unless one asks for it (`TENANT_LIVE_SERVICE=1`).
- **Fixed: on Windows, a restart, shutdown or logoff ended the background task without a clean
  stop.** The Tenant that `tenant service install` starts at logon was simply ended: no shutdown
  step ran, a turn in flight got no "I was stopped" notice, and the next start logged "The previous
  run ended unexpectedly". Windows was never telling it: a program that hides its console window is
  told about the end of a session through a window, not through its console, and Tenant listened
  only on the console. It now listens on a window of its own (never shown) and stops the way it does
  for any other stop request. Windows allows about five seconds; Tenant takes well under one when
  idle. `--system` was not affected: the service manager tells a service directly.
- **Fixed: a power cut soon after a settings change could leave `config.json` unreadable.** A save
  wrote the new file and renamed it into place without first flushing it to the disk. When the
  power went within seconds, the file could come back with the right name and length and nothing
  but zero bytes in it, and Tenant then refused to start (`config.json corrupt at line 1, column
  1`). Seen on Windows Server 2025 with the `--system` service. Every save of `config.json`, an
  agent's settings file, the cron jobs, the Discord cursor and the interrupted-turn record is now
  flushed before it replaces the old file; a flush that fails leaves the old file in place.
- **Fixed: `tenant service uninstall` and `tenant service stop` refused to run when `config.json`
  did not load.** They stopped at the same "config.json corrupt" error as everything else, so a
  service that could not start on a broken config could not be stopped or removed either. Both
  now print the error as a warning and carry on: neither needs anything from the config. `install`,
  `start`, `restart` and `status` still stop at the error.
- **Fixed: `tenant service install` on Windows needed an administrator.** From an ordinary terminal
  it failed with "Access is denied": the scheduled task was registered to start at any user's
  logon, which Windows allows only an administrator to set up. It is now registered for your
  account alone and needs no elevation. The same change removes two limits the old registration
  carried: Windows ended the task after 72 hours, and neither started it on battery power nor kept
  it running when the machine went onto it. A command line longer than 261 characters is no longer
  refused. `--system` is unchanged and still needs an elevated terminal.
- **Fixed: `tenant service restart` on Windows left Tenant running without its dashboard.** The new
  process started a fraction of a second after the old one was ended, found the dashboard's
  address still taken, and gave up on it, so `tenant service status` said "not reachable" and a
  `tenant update` would not have seen the new version come up. A `tenant serve` that starts now
  waits up to 10 seconds for an address that is in use.
- **The install scripts in a release no longer have their own header comment rewritten.** The
  release replaced the repository placeholder everywhere, including the comment that names it.
- **Log book housekeeping: a process whose lease has run out starts no further task.** The
  process holding the housekeeper lease learned it had lost it only at its next 30-second
  check. When that check was held up until the lease's minute had passed (a long write to the
  log book, the machine asleep), another process took the lease over while the first went on
  to the rest of its tasks. A run of the tasks now stops when its lease runs out, and what is
  left is done under the next lease. A task already under way is not interrupted.
- **Container sandbox: `full` networking no longer shares Docker's default bridge.** A command
  given `"network": "full"` ran on the default bridge, where every container without a network
  of its own lives and where containers reach each other: on a real engine a sandboxed command
  fetched a page from another container there. It now runs on a bridge Tenant makes for itself
  (`tenant-sbx`, created on first use) with traffic between its containers off. The command
  still reaches the internet, but not your other containers and not another sandboxed command.
  If a network of that name already exists and lets its containers reach each other, the
  command is refused with the fix (`docker network rm tenant-sbx`). Not changed: a `full`
  command can still reach services listening on the host itself.
- **Fixed: approving a write into a folder granted read-only never ran on a real engine.** When
  the container sandbox refused a write to a folder the profile grants under `read_roots`, an
  approved re-run added the folder as writable and kept the read-only grant, so the same folder
  was mounted twice and the engine refused to start the container ("Duplicate mount point").
  The refusal stood, so nothing ran unconfined, but the approval did nothing. A folder named by
  more than one grant is now mounted once, by its widest grant. Found by the first run of the
  live tests on a working engine.
- **Container sandbox: HOME is a folder of the container's own.** `HOME` was the work dir, so
  the dotfiles, caches and history a command wrote stayed in your folder on the host, where the
  next "fresh" container and your own tools read them. It is now `/home/sandbox`, a 64 MB
  in-memory folder only the sandbox user can enter, gone when the command ends. A command that
  needs a file to last writes it in the work dir.
- **Container sandbox: `cpu_seconds` is enforced, per process.** A profile's `cpu_seconds` is
  now a kernel CPU-time limit on each process in the container (`--ulimit cpu`). It stops one
  runaway process; a command that spreads its work over many is bounded by its time limit and
  by 2 CPUs, which is why `tenant sandbox probe` reports limits on this backend as partial.
- **Container sandbox: the image is built from `debian:trixie-slim`,** pinned by digest.
  bookworm, the base until now, left regular security support in July 2026. **Run
  `tenant sandbox image build` again after updating**: the backend never pulls or rebuilds on
  its own, and an image built before this keeps the old base.
- **SECURITY.md says who is trusted:** the local user account and every process running as it.
  The execution sandbox protects the host from a command the agent runs, not Tenant or the
  container engine from the user's other processes.
- **`tenant sandbox probe` and `tenant doctor` point out credential-looking names in `env_pass`.**
  A sandboxed command can read every variable it is passed, and with the network on can send
  it anywhere. When a surface's `env_pass` forwards a name that looks like a credential
  (`…_TOKEN`, `…_API_KEY`, `…PASSWORD`, `SSH_AUTH_SOCK`), both now say so, per surface
  (`env_pass_secret_looking` in `probe --json`). A hint only: the name is still passed, and a
  secret under a plain name is not noticed.
- **The container sandbox refuses a writable folder that is itself a git directory.** A bare
  repository (or a checkout's `.git` handed over directly) has its `hooks` folder and its
  `config` at the top of what the command could write, and git runs both on the host the next
  time it is used there. Such a folder is refused as the work dir and as a write root, with the
  reason; granted read-only it is allowed, and a folder that holds a checkout is unaffected.
- **The terminal app no longer sends a model's or a tool's text to your terminal as it came.**
  A carriage return or a terminal escape sequence in a command, in its output or in a model's
  answer could put words over the line before them, recolor or clear the screen, or retitle
  the window. An approval prompt drew the command the same way, so part of a command could be
  out of sight of the person approving it. An approval prompt now shows every character that
  draws nothing or moves other text as a marker (`⟨U+000D⟩`, `⟨U+202E⟩`), as the dashboard's
  approval card does. Everywhere else in the app, whole escape sequences (a tool's colors) are
  removed, a carriage return becomes a line break, and any other control character shows as a
  marker. What a slash command prints from stored text (a memory fact, a skill, a job's name)
  is treated the same way; where the app has styled such text its colors stay, but nothing in
  it can conceal text, move the cursor, clear or retitle. The dashboard and the log files
  already did this.
- **The container sandbox says when the engine cannot run anything, before the first command.**
  `docker version` and `docker info` answering does not mean the engine can start a container:
  a Docker Desktop stuck starting (seen after a WSL update) answers both, and every command
  then waited out its whole time limit and returned nothing. Before a surface first uses the
  `container` backend, Tenant now starts one check container through the same hardened
  arguments, with a 20-second limit. If it does not finish, the surface's commands are refused
  with that reason, and the check is retried with back-off. The check also reads what only a
  container can show: whether a user namespace is in effect (from its uid map) and the kernel it
  runs on. `tenant sandbox run` and `tenant sandbox selftest --backend container` apply the same
  check, and `tenant sandbox probe` reports its result.
- **The Security log says what boundary a sandboxed command had.** On the container backend,
  the record of a command (`4201`) now holds the image and the id its tag resolved to, every
  folder mounted and whether it was writable, the network, the limits, the names (never the
  values) of the environment variables passed in, how much the command
  wrote and whether that hit the output cap, and how long it took. **Corrected:** the record
  of an approved re-run (`4203`) said the command "ran outside" the sandbox even when the
  re-run stayed in a container with one more grant; it now says where it ran.
- **`tenant sandbox stop-all`** removes every Tenant sandbox container on the engine, running
  or not: the stop for a sandboxed command that must end now. It needs no running hub. A
  command whose container is removed ends as killed.
- **An approval to re-run a refused command covers that exact run.** When the container
  sandbox refuses a command and you approve the re-run, Tenant now takes a digest of what
  will run (the command, every mount, the network and the image the tag points at) before it
  asks and again just before the run. If they differ, because an image was rebuilt or a folder
  re-pointed while the prompt waited, nothing runs and the refusal says to ask again. The
  re-run is then started from the description that was hashed, with the image named by its
  id, not its tag, so nothing is looked up again between the last check and the run.
- **`config.json` can name the container sandbox's engine** (`container.endpoint`,
  `container.tls_cert_dir`): a local pipe or socket, `ssh://`, or `tcp://` with mutual TLS.
  **Fixed with it:** a `tcp://` endpoint that passed the TLS check was still launched with no
  TLS flags, because the environment that turns TLS on is stripped from the docker CLI, so
  the connection was plain HTTP. A `tcp://` endpoint is now always launched with
  `--tlsverify` and the CA, certificate and key from the certificate folder, and is refused
  when any of the three is missing.
- **The WSL kernel floor is checked against the kernel that is running.** `wsl --version` prints
  the installed kernel, and a WSL VM started before an update keeps running the old one. The
  floor (6.18.40) now also applies to the kernel the engine reports: below it refuses, and a
  running kernel that only trails the installed one is a warning that says to `wsl --shutdown`.
- **A container profile that would mount a protected folder is refused when the settings load.**
  A `container` entry in `exec_profiles` whose `read_roots` or `write_roots` contain, equal or
  sit inside Tenant's config or data dir, its binary, a credential store or the entry's own
  `deny_roots` was accepted, and every command on that surface was then refused at run time.
  The entry is now skipped at load with a message naming the grant and the folder.
- **Fixed: the start-up sweep never found a previous run's containers.** Commands were labelled
  with a per-process id, and the sweep looked for the install's id, so a container left by a
  crash was never removed. Every surface's container backend now uses the install's id.
- **`tenant doctor` has a `container sandbox` row.** When a surface uses the `container`
  backend it says whether the backend can run a command right now and, when not, the reason
  and the fix for that reason (install Docker, start it, update it, build the image, restart a
  stuck Docker Desktop). It starts one short-lived container. It is skipped when no surface
  uses the backend.
- **The container sandbox closes its wave-1 hardening** (TEN-455, TEN-456, TEN-457,
  TEN-458, TEN-460; TEN-438). The `docker` CLI is launched from its absolute path with
  an environment Tenant builds (no inherited `DOCKER_*` or `NVIDIA_*`) and an explicit
  `-H` endpoint; `tcp://` without TLS is refused, and so is running while a daemon answers
  on `127.0.0.1:2375` in the clear. The version floors now refuse rather than warn:
  Engine 29.4.3, runc and containerd by release line, Docker Desktop 4.44.3, and on
  Windows WSL 2.7.10 with a kernel at or past 6.18.40; seccomp must be on. The probe
  records the versions, user-namespace, LSM, seccomp profile and image store, caches only
  success and retries a failure with back-off. `"enforce": false` is rejected at load for a
  `container` profile. Every container runs under an in-container `timeout -s KILL`, so one
  orphaned by a crash still dies; the sweep at `serve` start removes a previous run's
  containers by a stable per-install label. Output is bounded as it arrives on every
  backend, and over the cap the container is killed at once. On an approved escalation the
  command re-runs INSIDE a fresh container with one grant (the refused folder, or the
  network for that command); only a Windows program a Linux container cannot run goes to the
  host, and an `sh` line is never handed to PowerShell. The approval prompt shows the exact
  command with control characters escaped and a risk line Tenant writes. Mount sources:
  a trailing dot or space anywhere is refused, 8.3 short names are expanded, and a socket,
  pipe or device is never a source. Refusal attribution reads a streaming scan of the whole
  output rather than the capped display string, so a refusal line that lands past the cap
  is still attributed and the same command is labelled the same way every run.
- **The MCP SSE gateway now requires a token. Existing SSE clients need one more setting.**
  `tenant mcp-memory --sse-addr` had no authentication, and a loopback bind kept other
  machines out but not the other programs on the same one, or a browser on it: the gateway
  took a request under any Host, from any Origin, with any content type. Now every request
  must carry `Authorization: Bearer <token>`, the token in `<config>/gateway-auth-token`,
  created on first start (the gateway prints where it is, never the token). It is a token of
  its own, not the dashboard's. **To update a client:** add that header to its configuration
  for the gateway; a client that cannot send a header should launch `tenant mcp-memory` over
  stdio. The gateway also refuses a request that carries another site's Origin; on a loopback
  bind it answers only to `localhost` or a loopback address on its own port; a message must be
  `application/json`; and each stream's endpoint carries a random `sessionId` that every
  message must send back. `tenant security audit` now reports the listener as authenticated,
  and `tenant doctor` audits the token file with the other secrets.
- **The SQL tools stay inside their database, and the engine enforces it.** `sql_query` was
  read-only by how a statement read: the text was classified and anything but a read refused.
  The classifier tracked `'…'` and `"…"` quoting but not SQLite's `` `…` `` and `[…]`, so a
  comment marker inside such a name could hide a second statement from it. `sql_query` now runs
  on a connection the database engine holds to read-only (`query_only`), so a change fails
  there whatever the text looked like, and the classifier reads all four quoting forms.
  `ATTACH`, `DETACH` and `VACUUM INTO`, which reach a file other than the configured database
  (and create one that is not there), are refused outright with no request for approval, and the
  connection itself allows no attached database. A plain `VACUUM` still runs once confirmed.
- **Fixed: `tenant serve` could stay down forever when the docker CLI stalled.** At start-up
  serve removes containers a previous run left behind, and it waited on that `docker` call
  with no time limit: on one Docker Desktop `docker ps --filter label=…` never returned, so
  the dashboard never came up and nothing was logged. The sweep now gives up after 20 seconds
  with a warning that says the CLI did not answer, and start-up carries on. It lists
  containers with their label and matches this install's itself, which answers where the
  engine's label filter did not. Every other `docker` call that manages the engine (version,
  info, image check, removal) has a 15-second limit too, and a stalled image check is no
  longer reported as "the sandbox image is not built".
- **The dashboard never fetches an address an answer names.** An image in the agent's Markdown
  was drawn as a picture, which a browser requests the moment the page shows it: a request no
  approval saw, to an address the model wrote. An image is now a link showing its description,
  and the dashboard's Content-Security-Policy loads images and media from the dashboard only
  (`img-src 'self' data:; media-src 'self'`).
- **Fixed: the Memory page's Knowledge time view** showed every fact ever learned, replaced
  and removed ones too, and on a narrow window its table squeezed the column names into
  one letter per line. It now shows the live facts, with **Show history** for the rest; the
  table's names and dates stay on one line and the table scrolls sideways instead; a long
  timeline scrolls inside its card.
- **Fixed: a judge send-back is said in the chat.** When the judge in the loop sent an answer
  back, the terminal app's answer just stopped, with the reason only in the activity feed. The
  chat pane now says "judge: sent back (1/3): … — your agent is trying again".
- **The agent answers with components** (TEN-517). A new built-in tool, `ui_render`, lets the
  model say "show this as a table" or "as steps" and hand over the data; Tenant draws it from
  a fixed template in the terminal app (a boxed table, ✓ ◐ ○ lines) and on the dashboard's
  Chat page (a real table, a checklist), in place of the tool card, and again when the page
  reloads. The model never writes markup: every value is text, and a bad shape gets a one-line
  error it can act on ("table: 14 columns, the limit is 12"). Caps: 12 columns, 200 rows, 200
  characters a cell, 50 steps, 32 KB a call. The `ui` tool is on by default, like the memory
  tools (`/disable ui` turns it off), and needs nothing configured. A new eval subset, `ui`, checks the model reaches
  for a component when the answer is one and stays in prose otherwise.
- **Choices and forms** (TEN-518). Two more component kinds: `choices` draws the likely next
  messages as buttons (numbered options in the terminal), and `form` asks you for values
  (text, a number, a pick list, a slider) with a Send button (one prompt per field in the
  terminal). A tap or a filled form starts your next turn, and that message is marked
  "via choices" or "via form" on both surfaces, so a model-written line is never mistaken
  for something you typed. The server fills the form from the saved call, checks every value
  (the option exists, the number is in range, the pick is one of the options) and refuses a
  message that would be a slash command; a form whose call is gone (a restart, a compaction)
  says so and sends nothing.
- **Activity beside the chat** (TEN-520). The dashboard's Chat page has a **Show activity**
  toggle that opens a rail of what the agent is doing as it happens, the same lines as the
  terminal app's feed: each tool call and its result, the judge's checks, a compaction, an
  error. The rail keeps the last 200 lines and sits below the chat on a phone.
- **The dashboard listens on port 9770 by default** (was 8770). On macOS, Apple's `sharingd`
  owns 8770, so a fresh install's `/dashboard on` failed with "address already in use". A
  saved `dashboard.addr` is unchanged; a config without one now serves at
  http://127.0.0.1:9770.
### Added
- **1Password.** A plugin over the `op` command-line tool with a service account token
  (`/configure onepassword`, the Integrations page, or `OP_SERVICE_ACCOUNT_TOKEN`). The agent
  lists the vaults the account can see (`op_vaults`) and the items in one (`op_items`), reads
  an item's shape with every concealed value replaced by its `op://` reference (`op_item`),
  and resolves one reference at a time with `op_read`, which is gated under `egress` and
  logged by reference, never by value; the value is scrubbed from the log book the moment it
  is read. `op_create` and `op_edit` (the `write` category; `allow_write` or
  `--onepassword-allow-write` skips the per-action prompt) keep credentials, with
  `generate_password` so a new password never passes through the model; `op_delete` archives
  and always asks. A `vaults` setting fences the agent to named vaults on top of the account's
  own scope. `tenant onepassword whoami|vaults|items <vault>` is the read-only one-shot;
  doctor checks the CLI and the token.
  A 1Password secret carries its own provenance, `vault`, and an unattended run may type it
  into a web form or a command line but never quote it into a message, a post, a mail, a
  search, a URL, a remote service or a helper's task: the unattended approver refuses that.
  It signs in one of three ways, the `auth` setting. A service account token is the default.
  `connect` calls a self-hosted Connect server's REST API (`connect_host` and a stored
  `connect_token`, or `OP_CONNECT_HOST` with `OP_CONNECT_TOKEN`): no `op` binary and no rate
  limits, and since a Connect server cannot archive, `op_delete` is refused there. `desktop`
  goes through the 1Password app on the machine (an optional `account`), which asks the
  person there to approve with Touch ID, Windows Hello or the system password. Desktop
  sign-in is for a person at the machine: a scheduled, Discord or iMessage turn is refused
  before `op` is started, the `vaults` allowlist is required because the approval covers the
  whole account, and doctor only lists the app's accounts, so it never raises a prompt.
- **`request_timeout` on a provider.** `providers.<name>.request_timeout` (a Go duration such as
  `"90s"`) bounds one request to that endpoint, chat, tokenize or embed. A request that hits it
  fails as endpoint-down, so fallbacks and health gating move on instead of the turn hanging on a
  stalled server; the caller's own cancel is still a cancel. Empty means no limit beyond the turn's.
  OpenAI-compatible kinds only; it reaches named helpers and fallback bindings too.
- **The Judge** (TEN-510, TEN-516): a decision model checks the agent's work. Cloudflare's
  Clef-flash (or any System One server) triages each prompt while the model works; for a
  task, it checks the answer is fully done, covers every part, claims nothing no tool did,
  and didn't hand the work back. A failing check sends the work back with a note (up to 3
  rounds by default, `/judge rounds` 1 to 5, not counted against the step limit); an answer
  it still can't confirm goes out marked "judge: not confirmed". A denied or blocked action
  is never retried for it. Off by default: `/judge use clef` prompts for the server's
  address, then its key (hidden; blank for none), asks the server once and switches on;
  `/judge on|off`; the Model page's Judge card. Saved as `judge` in config.json (kind,
  server, model, rounds), the key in credentials.json. Not applied to `/goal`, helper, peer
  or research turns; fails open with a one-minute pause when the judge is down.
- **The Quality model** (TEN-516): the model that grades Quality evals has its own name
  everywhere. `/eval model [set <kind> <model> [endpoint]|clear]` (was `/judge set`),
  `tenant eval --quality-model` (was `--judge-model`), the Quality page's "Quality model"
  card, and `improve.quality_model*` in config.json; the old `judge_loop` and
  `improve.judge*` keys migrate on load and are never written again.
- **The dashboard's Chat streams and reads like a document** (TEN-515). The answer appears as it is
  written and settles rendered from Markdown (headings, lists, code, tables, task boxes). A tool call
  is a card you can open to what was asked and what came back, with a link into Logs; a failed call
  is open already. Opening or reloading the page shows the last 20 exchanges of the conversation.
- **A readable terminal app** (TEN-513, TEN-514). The conversation is turn blocks: a header with
  who, the time and the model, the text rendered from Markdown (headings, lists, code panels,
  tables, task boxes) and wrapped at the pane width, never mid-word. A tool call is one row inside
  the block where it happened; Ctrl+O opens every row to its arguments and result, and a failed call
  is open already. The line under a running answer says what the agent is doing and for how long.
  The activity feed groups a turn's lines under a header with the time and the first words of the
  message, and the context line is one line. `/feed off` and Alt+F hide the feed for a wider
  column; the choice is saved (`tui.feed` in `config.json`). The Markdown engine is an in-house
  copy of goldmark under `internal/md` (MIT; see its README), so `go.mod` gains nothing.
- **Images** (TEN-493): paste a picture into the TUI with Ctrl+V (Alt+V on Windows), drag image
  files in, or `/image <path>`. Discord and iMessage photos reach the model too, and
  `os_read_image` and `web_screenshot` now show it the picture instead of describing the file.
  Images are saved under `<data>/attachments`, scaled to 1568 px, and kept for the last three
  exchanges (at most 8 per request). Tenant tests at launch whether a local model can see;
  `/model vision on|off|auto` (`vision` on the provider) overrides it, and a model that can't
  gets a note instead. `tenant eval --subset vision` checks it end to end.
- **GLM tool calling** (TEN-503): a `glm` tool-call format for Z.ai's GLM-4.5 family and later (the
  `<tool_call>name` + `<arg_key>`/`<arg_value>` shape its chat template writes), picked by name
  for models called glm/chatglm, offered in setup, the dashboard and `/model`, and tried by the
  server check. The parser keeps typed values, reads a call cut off by max_tokens, and hands the
  JSON and Hermes shapes some GLM servers write to the Qwen parser.
- **iMessage passive and respond modes.** `/imessage passive` reads every text and answers
  none; `/imessage respond` answers the allowlist and `imessage.operator`, and only in a
  1:1 iMessage chat. Group chats, SMS and RCS never drive the agent, and can no longer
  approve an action either. A text the responder doesn't answer is logged as an
  `imessage` Observed event (log alerts can act on it) and shown in the activity feed.
  The dashboard's Access page has the same switch. The allowlist now applies per message,
  not when the responder starts.
- **iMessage shows Contacts names.** On a Mac, chats, messages, the activity feed and
  Observed events name the sender from Contacts ("Pat Lee (+15550001111)"), read-only
  from the Contacts database under the same Full Disk Access. Allowlists still match
  the handle.
- **Turning iMessage on gives the agent its tools at once.** `/imessage passive` or
  `respond` (and `/enable imessage`) turn on the `imessage_*` tools live: no
  `--imessage` flag, setup or restart.
- **The iMessage responder runs over BlueBubbles.** Set a BlueBubbles URL and it answers
  texts from any OS, not only a Mac. Messages on a Mac stays the default.
- **Background processes** (TEN-490): `os_exec background: true` starts a command and returns
  its id at once, and a command still running at its timeout is moved to the background instead
  of being killed. `os_process` lists, reads (`log`, paged like a file), waits for, feeds (`write`
  one line to stdin) and kills them; logs live under `<data>/proc/`, processes die with Tenant,
  and a finished one is forgotten after an hour. Host surfaces only: a sandboxed surface keeps
  the kill-at-timeout runner.
- **Read-only commands run without a prompt** (TEN-491): `ls`, `cat`, `rg`, `git status`, `brew
  list`, `find` without `-delete`/`-exec` and the like skip the exec prompt on the host and
  Discord when every segment of the command only looks and nothing redirects; iMessage stays
  deny-by-default. A category deny and the operator's rules still bind.
- **Command rules** (TEN-491): `/permissions add os_exec(brew install *) allow` (or `deny`,
  `ask`) decides a command by its text, per segment of a compound command: any deny denies,
  else any ask asks, else allow when every segment matched. `os_exec(git push)` is that command
  alone. "Always" on an exec prompt now saves the command's family as such a rule instead of
  opening all of exec.
- **Paged file reads** (TEN-492): `os_read_file` takes `offset` and `limit` (lines) and a cut
  read ends with `next_offset`; a page is ~100K characters (was a 64 KB cap with nothing past it).
- **`tenant service`** (TEN-498): `install`, `uninstall`, `status`, `start`, `stop` and
  `restart` run Tenant in the background through the OS: a LaunchAgent on macOS (logs in
  `~/Library/Logs/tenant/`), a systemd user unit on Linux, a scheduled task at logon on
  Windows, or with `--system` a Windows service running as SYSTEM. `install --print` shows
  the unit without installing it; `restart` waits for the running turn unless `--now`.
  `tenant setup` offers the install at the end and `tenant doctor` reports the service.
- **An OS restart or shutdown mid-task loses nothing** (TEN-499). The first seconds of a
  stop cut the turn, record it in the archive and tell the operator's channel; after boot
  Tenant posts a reminder for the cut turn and catches up the Discord DMs sent while it was
  down. Nothing is re-run on its own. `os_write_file` and `os_edit_file` write through a
  temp file and a rename, so a kill mid-write leaves the original intact.
- **`tenant update`** (TEN-500) checks the release, verifies the checksum (and the cosign
  signature when cosign is installed), smoke-runs the new binary, backs the data up to
  `<data dir>-backups/pre-update-<version>.tenant-backup`, swaps the binary keeping
  `tenant.prev`, restarts the service and confirms the new version answers; on failure it
  puts the old binary back. `--check`, `--version vX.Y.Z`, `--yes`, `--now`, `--force` and
  `--rollback`. Serve checks for a newer release once a day and writes one log-book line;
  `"update_check": false` turns that off. Nothing is applied automatically, and a dev build
  refuses to update.
- **One-line install** (TEN-501): `install.sh` and `install.ps1` ship with every release,
  verify the SHA-256 against `checksums.txt` and install to `~/.local/bin` or
  `%LOCALAPPDATA%\Programs\tenant` without sudo or admin rights. A packaging CI job installs
  a snapshot through both scripts on all three OSes.
- **Install, service and update guides, and a release smoke job** (TEN-502): QUICKSTART and
  the README carry the one-liners; after each public release a job installs it through the
  scripts on all three OSes, checks the version and the absent quarantine mark, renders the
  service unit and reinstalls through `tenant update`.

### Changed
- **`team_await` returns on news, not on a clock** (TEN-529). It used to block until every
  helper had finished or three minutes had passed, then report "timed out" with nothing new and
  get called again: on one machine 101 of 127 awaits returned at exactly 3m0s with helpers still
  working, a full-context planner call each. Now it returns as soon as a helper finishes (that
  result comes back) or a helper messages the orchestrator (the message comes back, drained so
  `team_check` doesn't repeat it), and says who is still running. The orchestrator awaits again
  for the rest. Only this conversation's helpers wake it, as `team_await` already reported only
  them. The ceiling with no news at all is 30 minutes; `tenant orchestrate --await-timeout` now
  means that ceiling. A stuck helper is still the run budgets' job, and its cancel wakes the await.
- **Team-run limits are off by default** (TEN-508). Tokens per run (was 500,000), estimated
  cost ($25), time (30m), tool calls per run (256) and per answer (64), and helpers per run
  (16) no longer stop a run unless you set them under `budgets` in config.json. A value you
  already set keeps working. The cost rates no longer default to guessed hosted prices
  ($15/$75 per million), so there's no cost estimate until you set them. The machine guards
  stay on: 4 helpers and 4 browsers at once, 1000 bus messages. `/agents limits` and the
  dashboard's Helpers page show every limit, its value and its key. Alert investigations
  keep their own ceilings; their $5 cost ceiling, like any cost limit, needs the rates.
- **The surfaced tools stay put for a whole session** (TEN-505). Tool ranking used to pick
  a new top-K for every turn, and since the tools array sits at the top of the prompt,
  any change threw away the model server's prefix cache for the whole conversation.
  Now ranking only adds tools: earlier picks keep their place, new ones are appended,
  and tools loaded with `load_tool` stay too, so the array changes only when it grows.
  A turn where ranking fell back to the whole catalog (a failed query embedding) is
  sent but doesn't stick. `/clear`, `/compress` and automatic compaction start a fresh
  set. `per_turn_tool_ranking: true` in config.json brings back per-turn ranking.
- **Dashboard cleanup** (TEN-402): http://localhost:8770 (and [::1]) reaches a loopback dashboard
  without being added to `allowed_hosts` (TEN-414); the cron form offers preset schedules, with the
  cron line still typable (TEN-420) and a failed job's row shows its error (TEN-427); the research busy refusal is in
  plain words (TEN-413); a connector URL's key stays out of the system log and of connect
  errors (TEN-409).
- **`os_exec` works like a Claude Code shell (TEN-489).**
  - It takes `workdir` (default: your home folder, never Tenant's own directory) and `timeout`
    (default 120s, up to 600s; it was a fixed 60s).
  - Long output keeps its start **and** its end, where errors are, up to 30 KB.
  - With no `exec_profiles` entry, the TUI, dashboard, Discord and iMessage run commands on the
    host behind their approvals. The old dry run ran a command the sandbox refused a second time
    on the host, so installers ran twice. Cron keeps its sandboxed default, and any
    `exec_profiles` entry opts a surface back in.
  - On the host a command starts in its own session: `sudo` and other prompts fail at once
    instead of hanging or grabbing the TUI's terminal. A timeout kills everything the command
    started, and a backgrounded child no longer hangs the call. `SSH_AUTH_SOCK` passes through,
    so git over ssh works.
  - Under launchd, Tenant fills in the login-shell PATH (`path_helper`, plus Homebrew), so `brew`,
    `node` and friends are found.
- **Fewer dead ends for the agent (TEN-489).**
  - An object or array argument sent as JSON text (Qwen via vLLM does this) is decoded instead
    of rejected, so `editJiraIssue`'s `fields` works.
  - A sandbox refusal is noticed even when the command exits 0 (`… || echo DENIED`, `| head`), so
    a dry run re-runs it on the host as it should.
  - A file-tool write outside the writable roots asks (`os_write_outside`, destructive) instead of
    being refused (so `/tmp` works with an approval). Protected and secret files stay hard
    refusals.
- **The destructive check is narrower (TEN-489).**
  - `rm -r` counts as destructive only for `/`, a top-level folder, a home folder or its direct
    child, `.`, `..` or `*`. `rm -rf node_modules` is an ordinary command again.
  - `shutdown`, `reboot` and `init` count only as commands, so `git log --grep=reboot` is fine,
    and `git log --format=…` is no longer a "disk format".
  - Newly caught: `diskutil erase…` and `bash -c "$(curl …)"`.
  - `wiki_save` and the gated CRM tools are writes, not destructive.

### Fixed
- **A helper on another backend can spawn again.** A named agent whose provider was not the
  main one (`agents.QA.provider: claudecode` with a vLLM main model) failed every spawn with
  `resolve embedder role: no factory registered for backend "vllm"`: its router registered the
  shared embedder's profile but not the embedder's backend, so only a helper on the same
  backend as the embedder could be built. The embedder's backend is registered on every
  helper's router now.
- **Cron no longer hangs Tenant on a daylight-saving fall-back day.** The scheduler's next-run
  search rebuilt each hour with `time.Date`; on a day where 01:00 happens twice (US: 2026-11-01)
  that picked the first 01:00, added an hour, landed on the second 01:00, and picked the first one
  again, forever. A `cron_add` whose first run fell on or after that day spun at 100% CPU with the
  scheduler locked, so the turn never ended and `cron_list`, the ticker and the cron pages all
  blocked; from Oct 31 every daily job would have done the same at its reschedule. Hours now
  step in absolute time, every step is guaranteed to move forward, and a regression test crosses
  both the fall-back and the spring-forward day.
- **The Judge no longer sits out long turns.** A check's state could reach 56,000 characters
  (100 tool calls), which a 9B judge on a pair of Tesla T4s takes 20 s to read, and the client
  gave up at 10 s: `judge unavailable; answers go out unchecked` on every long turn. The state is
  now budgeted at 12,000 characters (the request and the answer at 3,000 each, then the newest
  tool calls, outputs for the newest 8), it is sent request-first so a truncating server drops old
  tool calls rather than the ask, the client waits 30 s, and each `⚖ judge` line says what the
  check cost (`· 3114 tokens, 3.4s`).
- **A quick command's output is never lost.** `os_exec` on the host could run `printf ok` and
  get `(no output)`: the sandbox's process starter let Go's `Wait` close the stdout pipe the
  moment the child exited, before the reader had drained it (it showed as a flaky
  `TestLoggingEndToEnd` on CI). The process now owns its stdout pipe, `Wait` leaves it alone,
  EOF comes when the last writer is gone, and a kill closes it.
- **A pasted image shows at once, and Backspace removes it.** In a terminal narrower than
  the footer (about 140 columns once tokens are counted), the footer wrapped and the
  input stopped redrawing, so a pasted `[image N: …]` tag appeared only after Enter. The
  footer now fits any width, says how many images are attached, and Backspace right after
  a tag deletes the whole tag and its image. A pasted image path with spaces attaches as
  one file. On a Mac, use Ctrl+V for images: terminals keep Cmd+V for their own text
  paste (the footer says "Ctrl+V image"). `--vllm-tool-format`, `tenant model add
  --tool-format` and `/model add` now list `glm` in their help.
- **A named self-hosted model gets its real context window** (TEN-507). Tenant read a
  vLLM server's `max_model_len` only when the provider's model was left blank, so naming
  the model (e.g. a 500K `glm-5.3-flash`) held it to the 128K default. Launch,
  `/model use`, fallbacks, planner-big, agent profiles and the judge now look the named
  model up in `/v1/models` and use its length (and the served casing of its name); an
  unlisted model or an unreachable server keeps the default.
- **Waiting on a job no longer cuts the turn short** (TEN-506). The repeat guard now
  counts a round as a repeat only when the same tool calls return the same results (as
  the model sees them, after the context cap), so a poll whose output changes keeps
  going until the loop ceiling. It trips after 8
  identical rounds instead of 3, is set live with `/ceiling repeat <n|off|default>` (0 = off) or the dashboard's Model page (saved as
  `repeat_guard`), and is reported as "stuck repeating the same tool calls" with its own
  event (turns 2004), not as "loop ceiling hit".
- **A corrupt `config.json` is no longer overwritten.** Tenant refuses to start on it and
  names the line and column where it broke. Before, the first setting saved from the
  defaults it fell back to (a dashboard toggle, a permission preset) wrote an empty config
  over the file.
- **The README quickstart runs:** `tenant tui --backend echo`. Flags go after the command
  name. The help text now lists every backend: `echo`, `vllm`, `anthropic`, `claudecode`.
- **`tenant agents …` honors `--config` and `--data`.** Before, it edited the default
  config, and could save a flag as the agent's model.
- **`tenant <command> --help` shows the command's help for every command.** Commands that
  read a subcommand or a task first used to fail with a usage error.
- **`budgets.max_wall_time` accepts a duration such as `"30m"`.** The `budgets` keys are now
  documented in docs/orchestration.md.
- **The eval baseline diff and the soul-nudge gate find their baseline under the data dir**,
  wherever Tenant starts, not only when it runs from a checkout.
- **`/setup` text prompts in the TUI accept typing.** The Model, Endpoint, Embeddings,
  gateway-address and API-key prompts never focused the input box, so keys were dropped
  and Enter saved a blank value.
- **Switching to the `claudecode` provider no longer reports it UNREACHABLE** and no longer
  starts an endless auto-reconnect loop. Its `claudecode://` endpoint is a local CLI, not
  an HTTP server.
- **`/disable` then `/enable` rebuilds a plugin from its current config.** A settings change
  to GitHub, Atlassian, Google, X or SimpleFIN, or to an MCP connector, now applies without a
  restart. Before, re-enabling reused the copy built from the old settings.
- **Claude Code's built-in tool calls show in the dashboard, TUI and turns log** (TEN-481),
  named `claude:Read`, `claude:Bash` and so on. Under the `claudecode` provider they used to
  run unseen inside `claude -p`.
- **The startup check no longer reports the `claudecode` provider UNREACHABLE** (TEN-482). It
  looks for the `claude` program instead of probing `claudecode://auto` over HTTP.
- **SQL, wiki, CRM, iMessage and Discord pick up config changes on `/disable` then `/enable`**
  (TEN-483), with no restart. Research and peer sharing follow a wiki moved to a new folder.
  Flags passed at launch still win, and a skill turned off in config.json stays off. Setup
  rejects a folder as the SQL database path.
- **`tenant setup` → Modify opens a list of sections** (TEN-477). Pick one, change it, and come
  back; Skills asks which skill to edit instead of walking every one.
- **The wiki tools name the wiki folder** (TEN-478), so the model doesn't have to search the
  disk for it.
- **Deep research no longer saves the model's planning notes as the report** (TEN-480). A
  report cut off by the token limit, or made mostly of planning, is retried once and otherwise
  fails the run.
- **A mode change on the Approvals page is no longer undone** when the settings watcher ticks
  before the change is saved (TEN-428).
- **The main agent sees helpers added, renamed or removed while it runs** (TEN-405).
- **Windows: hard-killing tenant.exe no longer leaves its headless Chrome running** (TEN-401).
  Tenant runs its children in a job that Windows closes with it, and removes profile folders
  left by earlier runs. Sign-in browsers still stay open after Tenant exits.

### Security
- **Dashboard sign-in** (TEN-403, TEN-415): after five wrong keys from one address, each
  further wrong key doubles a wait (up to a minute) during which that address gets 429;
  `tenant doctor` warns when the sign-in key is under 32 characters. The sign-in cookie no
  longer signs a request another site or another port on this computer started (an embedded
  image, a script, a fetch): the browser's Sec-Fetch-Site says so, and such a request gets 401
  with credential "cross-site cookie" in event 2103; page navigations are unaffected.
- **X sign-in:**
  - a callback without the sign-in's state is ignored rather than aborting the sign-in;
  - a busy callback port fails at once;
  - a second callback can't block the flow.

### Removed
- **The Linux and Windows `restricted` sandbox backends**: bubblewrap, and bubblewrap inside
  WSL2. `restricted` is now macOS-only (Seatbelt).
  - Linux and Windows run commands on the host until the container backend ships
    (docs/plans/docker-sandbox-plan.md). On Windows that means PowerShell, and `cmd /C` for
    cron.
  - An `exec_profiles` entry that names `restricted` there fails closed when it enforces.
  - A local MCP server with the default sandbox doesn't start there until its entry sets
    `"sandbox": "host"`.
  - `TENANT_SANDBOX_WSL_DISTRO` is gone.
- **`gateway.mode: "both"` and `tenant setup --both`.** One `mcp-memory` process serves one
  transport, so "both" never served stdio as well. A saved `"both"` loads as `"sse"`, which
  is what it already did.
- **The `deploy/launchd/com.tenant.serve.plist` template.** `tenant service install` writes
  the unit.

## 0.1.0 (2026-09-29)

The first tagged release. It has Windows, macOS and Linux binaries for amd64 and arm64,
with checksums and SPDX SBOMs.
