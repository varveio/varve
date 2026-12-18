# Refresh on a schedule

Measure a registered path each night and keep a log of the result.

## Before you begin

Choose a registered folder on a local disk that the job can read live.
Find the absolute path to the Varve executable and choose the record the
job should use.

For the example, start in an empty folder on a disk you want to add. This
setup writes one output file and registers its folder.

<!-- example: seed=empty -->
```sh
mkdir -p lab/runs/42 lab/runs/43
head -c 4096 /dev/zero > lab/runs/42/out.dat
varve storage add lab --slug work
varve register ./lab/runs/42
```

## 1. Try the refresh by hand

This job allows an hour for a live read. It replaces the recorded observation
only after a complete read.

<!-- example: continue -->
```console
$ varve refresh "$PWD/lab/runs/42" --max-duration 1h --require-full
Refreshed work:…/lab/runs/42 (1 file, … on disk)
…
Coverage:       full
…
```

## 2. Schedule the command

Open your crontab with `crontab -e`. Replace the example paths with your
record, executable and folder. This entry runs at 02:15 each night and
appends the output and any failure code to `varve-refresh.log` in your home folder.

```text
15 2 * * * VARVE_HOME="$HOME/.varveio" /usr/local/bin/varve refresh "$HOME/lab/runs/42" --max-duration 1h --require-full >>"$HOME/varve-refresh.log" 2>&1 || { code=$?; echo "varve refresh exited $code" >>"$HOME/varve-refresh.log"; exit "$code"; }
```

For a systemd timer, put the refresh command in the service's `ExecStart=`
and set its `Environment=VARVE_HOME=/path/to/record`. Use absolute paths
in both settings. The service sends its output to the journal by default.

## Check it worked

After the first run, check the log for `Refreshed` and `Coverage: full`.
The cron entry prints the exit code on failure. Exit 1 means the command
could not do what you asked. The log also keeps Varve's error message.
For a read that stopped early, see [Troubleshooting](troubleshooting.md#the-scheduled-refresh-could-not-read-the-path-in-full).

## Next

[Refresh](../concepts/refresh.md) explains what a run stores.
