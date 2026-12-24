# iPad fixture app

A small app whose screens change after a known delay. The iPad work on the
Appium observer is checked against it: a step's measured time can be compared
with what the app really did.

It runs in the iOS Simulator and needs Xcode. Do not commit the built app.

```bash
# Boot an iPad simulator first; this builds the app and installs it there.
scripts/ios-fixture-app/build.sh

# Build only, into a directory of your choice.
INSTALL=0 scripts/ios-fixture-app/build.sh /tmp/fixture
```

The bundle id is `com.apexload.fixture`. Every button's accessibility id is
its title. A button's result appears in one label, whose accessibility id
changes to the result's name, so `params.ready` can name it (the results of
`push` and `back` are screens instead). Tap `reset`
between two taps of the same button, or the result is already there.

| Button | Result | What happens |
| --- | --- | --- |
| `delay0`, `delay500`, `delay1000`, `delay3000` | `ready0` and so on | The result appears after that many milliseconds |
| `spin2000` | `spun` | A loading indicator turns for 2 s, then the result appears |
| `animate` | `animating` | A square moves without end, so the app is never still |
| `calm` | `calmed` | The square stops |
| `nothing` | none | The tap changes nothing |
| `freeze8` | `thawed` | The main thread stops for 8 s |
| `freeze3` | `thawed3` | The main thread stops for 3 s |
| `freezeforever` | none | The main thread stops for good. Only closing the app ends it, which took over a minute on the simulator |
| `busy` | `busydone` | The main thread is blocked for 100 ms at a time, without a pause, for 8 s |
| `busy90` | `busy90done` | The same with a pause of 10 ms between two blocks |
| `crash` | none | The app crashes (SIGTRAP) |
| `abort` | none | The app crashes (SIGABRT) |
| `segv` | none | The app crashes (SIGSEGV) |
| `exit0` | none | The app ends itself |
| `reset` | `idle` | The result label is put back |
| `work` | `worked` | A fixed amount of work on the main thread, in 200 slices. The label shows how long it took. Compare that time with nothing watching and with a step waiting: the difference is what watching costs |
| `twoindicators` | `oneleft` | One indicator turns for 3 s beside one that is stopped. Both stay on the screen afterwards, stopped |
| `highlight` | none | The button is selected for 0.4 s, then the screen is as it was |
| `fetch` | `fetched` or `fetchfailed` | Requests the address in the field `url` and shows the status. Plain HTTP is allowed |
| `push` | `detail` | A second screen slides in, as in an app with a navigation controller. It has the label `detail` and the button `back` |
| `back` (second screen) | `list` | The second screen slides out. The label `list` is always on the first screen |
| `signin` | none | Opens the address in the field `url` in a web sign-in sheet, or `http://127.0.0.1:8080/` when the field holds no web address. iPadOS asks first whether the app may use it to sign in |
| `dialog` | none | iPadOS asks whether the app may send notifications. It asks once per installation |

Launch arguments change how the app starts (`arguments` of
`mobile: launchApp`):

| Argument | What happens |
| --- | --- |
| `-launchBlock 6` | The main thread stops for 6 s before the first screen |
| `-launchCrash 0.5` | The app crashes 0.5 s after its start |
| `-clock 1` | A row of black and white cells near the bottom shows the time in every frame, for [device-timing-calibration](../device-timing-calibration/README.md) |

While a screen slides, the elements of both screens are in the app's view
hierarchy. To check that APEX does not take the screen sliding away for the
next one, tap `push` with `params.ready` `detail` and then, without think
time, `back` with `params.ready` `list`: the second step must be timed, not
"already there".

The app also logs each result with its time:

```bash
xcrun simctl spawn booted log stream --predicate 'eventMessage CONTAINS "APEXFIXTURE"'
```
