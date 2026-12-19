# Smart upload limits

[简体中文](upload-policy.md) | **English**

Back to [README](../README.en.md).

Smart upload limits automatically adjust Transmission's upload limit based on hourly usage, time of day, sustained speed, and usage over a rolling 24 hours, consecutive days, and a rolling 30 days. The Synology package `twui-helper` applies them continuously on the NAS, so closing the web page does not stop them.

They reduce total upload and long periods of high-speed upload, **but cannot guarantee that your ISP will not throttle you**. The defaults are conservative estimates, not ISP standards.

For the implementation, formulas, API, and tests, see [smart upload limits architecture](upload-policy-architecture.md) (Chinese).

The Web UI calls this feature **Smart upload policy**. Names in bold below match the English interface.

## Requirements

- Web UI 2.3.0 or later and `twui-helper` 1.1.0 or later.
- Synology login entry mode; see the [package installation steps](helper.en.md#install). Smart upload limits alone do not need relocation permissions, but the installation wizard still requires authorized roots.
- Only Transmission's torrent uploads are managed. Other programs on the NAS and other devices at home are not counted.

## Turning it on and off

1. Open **Settings → Bandwidth limits → Smart upload policy** and turn on the switch.
2. If Transmission's alternative speed limit is in use, the page asks for confirmation. After you confirm, the service takes over the normal limit first and the alternative limit is turned off afterwards, so upload is never unlimited in between.
3. If your ISP has already throttled the line, turn on **Line is already throttled**: upload is fixed at the minimum speed. Turn it off once the line recovers; the daily and monthly budgets then recover over three weeks at 40%, 70%, and 100%.

While the feature is on, the service manages the upload limit and the global peer limit. They are read-only in the settings page, and configuration imports skip them.

Turning the feature off restores the upload limit, its enable switch, and the global peer limit to their values from before it was turned on.

## Default rules

| Rule                   | Default                                                                                                                   |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Maximum speed          | 500 KB/s                                                                                                                  |
| Time of day            | 00:00–07:00 500 KB/s, 07:00–18:00 400 KB/s, 18:00–24:00 150 KB/s, with 40%, 40%, and 20% of the daily budget respectively |
| Rolling 1 hour         | 1 GB                                                                                                                      |
| Sustained high speed   | Above 200 KB/s for 60 of the last 75 minutes: drop to the minimum speed for 30 minutes                                    |
| Rolling 24 hours       | 10 GB; after 4 hours of high speed in total, the cap drops to 200 KB/s                                                    |
| Consecutive heavy days | If each of the previous two days reached 75% of the budget, the current day's budget is halved                            |
| Rolling 30 days        | 250 GB                                                                                                                    |
| Global peer limit      | 200                                                                                                                       |
| Minimum speed          | 30 KB/s                                                                                                                   |

- Each rule calculates its own allowed speed and the lowest one applies. When a budget runs out, seeding continues at the minimum speed instead of stopping.
- Usage is estimated as 1.1 times the torrent data to account for protocol overhead. 1 KB = 1000 bytes; 1 GB = 10^9 bytes.
- Because the minimum speed is always kept, usage in a window can slightly exceed its budget. With the defaults, the designed upper bound for a rolling 24 hours is about 12.9 GB.
- The service checks every 30 seconds. After an abnormal restart, Transmission first uses the old limit it saved itself, and the service rewrites the limit within about 30 seconds at most. **If no upload limit was enabled originally, upload is unlimited during that time.** Before turning on smart upload limits, we recommend setting the normal upload limit to 500 KB/s on the same page and saving it.

## Status reference

| Status                                             | Meaning and what to do                                                                                                                              |
| -------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Overridden by alt-speed**                        | The alternative speed limit or its schedule is active, so smart upload limits have no effect for now. Turn off the alternative limit to resume      |
| **Limit ineffective**                              | Actual upload stays above the limit, usually because some torrents are set to ignore the global limit                                               |
| **Transmission unreachable**                       | The service cannot connect to Transmission; it continues automatically once the connection is back                                                  |
| **Ledger reset (50% daily budget)**                | The usage file was corrupted and has been backed up; the budget runs at 50% for 24 hours                                                            |
| **Snapshot invalid** (the saved original settings) | The service has stopped writing limits. Confirming accepts Transmission's current settings as the original values and turns smart upload limits off |
| **RPC target changed**                             | The RPC URL differs from the one in use when the feature was turned on. Confirm that it is the same Transmission, or discard the old record         |

When the package is stopped or upgraded, the service first lowers the upload limit to about 85 KB/s or less to prevent high-speed upload while it is not running. Turn smart upload limits off before uninstalling the package; otherwise Transmission stays at the lowered limit.

## Logs

The files are in `/var/packages/twui-helper/var/`. None of them contain passwords, RPC URLs, torrent names, or trackers.

| File                 | Purpose                                                                                                                                                                                              | Retention                    |
| -------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| `twui-helper.log`    | Runtime log: starts and stops, limit changes and reasons, cooldowns, disconnects and recoveries, external changes, and hourly usage summaries. The same ongoing error is logged at most once an hour | 10 MiB per file, 3 old files |
| `upload-audit.jsonl` | Audit log: actual upload, the limit in effect in Transmission, and how long each rule applied, recorded every 5 minutes, plus all status events                                                      | 5 MiB per file, 5 old files  |

If the service is killed, at most about the last 5 minutes of audit statistics are lost. Status events are written immediately and are not affected.

<a id="acceptance-report"></a>

## Acceptance report

The report is recalculated from the audit log and does not use the limiter's own usage statistics, so it can also reveal errors in the limiter's calculations.

Under **Settings → Bandwidth limits → Acceptance report**, choose 24 hours, 48 hours, 7 days, or 30 days. You can also download the report and the raw audit log.

| Check             | Fails when                                                                    | Warns when                                         |
| ----------------- | ----------------------------------------------------------------------------- | -------------------------------------------------- |
| Data coverage     | —                                                                             | Below 95%                                          |
| Unlimited time    | More than 120 seconds in total                                                | It occurred but stayed within that                 |
| Over the limit    | 2 consecutive segments (about 10 minutes) above 1.25 times the allowed amount | Only a single segment                              |
| Window usage      | Usage over 1 hour, 24 hours, or 30 days exceeds the designed upper bound      | Over the budget but within the upper bound         |
| Limit writes      | Failing continuously for more than 10 minutes                                 | Occasional failures                                |
| Abnormal states   | Original settings corrupted or connection target changed                      | Disconnects, restarts, external changes, and so on |
| Ledger comparison | Usage for a complete calendar day differs by more than 2%                     | —                                                  |

- **Insufficient data** means less than 24 hours of active running time. **Not covered** means the selected range is shorter than that window; for example, a 48-hour report cannot check 30-day usage. Neither counts as a pass.
- The report only shows that the policy ran as designed. It does not mean your ISP will not throttle you.

## NAS acceptance

1. Install the new Web UI and package, then turn on smart upload limits.
2. Use the system normally for at least 48 hours; you do not need to watch it. During this time, do not change the limits by hand, toggle the alternative speed limit, or restart Transmission, or the report will record these as warnings.
3. On your computer, run this in the repository directory:

   ```sh
   npm run accept:nas -- --url http://<NAS-address>:9091 --audit-hours=48
   ```

   With `--audit-hours` given explicitly, acceptance fails whenever no audit report can be obtained, for example because the service exited partway. Without it, environments that do not have the package installed skip this check.

4. A "Pass" verdict is all you need. If you get a warning or a failure, download the report and audit log before analyzing it.
5. Turn smart upload limits off and confirm that the upload limit and peer limit return to their original values.
