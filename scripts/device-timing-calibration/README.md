# Device timing calibration

Compares the UI time that APEX reports for a step (`ui_ms`) with a video of the
same screen, and prints how far the two are apart. The published figures are in
`docs/PROTOCOL_SUPPORT.md` (**Settle timing accuracy**).

It works with the [iPad fixture app](../ios-fixture-app/README.md) on the iOS
Simulator. The app, started with `-clock 1`, draws the wall time into every
frame as a row of black and white cells. The simulator, the generator and the
video therefore share one clock, and the video's own times are not needed for
the comparison.

## Run it

Needs a Mac with Xcode, a booted iPad simulator, Appium with the XCUITest
driver, and a controller with a generator on the same Mac. Close other work
first: a busy Mac delays the simulator, the driver and the recorder alike.

```bash
out=$(mktemp -d)
swiftc -O scripts/device-timing-calibration/frames.swift -o "$out/frames"
scripts/ios-fixture-app/build.sh "$out/app"
```

1. Put the simulator's udid into a copy of `ipad-fixture.json`
   (`xcrun simctl list devices booted` shows it).
2. Record the screen: `xcrun simctl io booted recordVideo --codec h264 "$out/screen.mov"`.
3. Run the script with one virtual user in an observer group and 30 iterations.
4. Stop the recording with Ctrl+C and wait until it says that the file is written.
5. Compare. `transactions.jsonl` is in the run's archive folder:

```bash
label=0.045,0.435,0.16,0.466
screen=0,0.04,0.95,0.47
go run ./scripts/device-timing-calibration \
  -frames "$out/frames" -video "$out/screen.mov" -transactions transactions.jsonl \
  -step delay0=$label -step delay500=$label -step delay1000=$label \
  -step push=$screen -step back=$screen
```

`-step` names a step and the part of the screen where its result shows (left,
top, right, bottom, from 0 to 1). The regions above fit the 11-inch iPad Air in
portrait. A region must hold nothing that moves on its own, such as the
status bar's time, a loading indicator or the clock, and nothing that the tap
changes before the result does. Repeat `-video` for the clips of one run, in
their order. `-json` prints JSON.

The steps of `ipad-fixture.json` wait for a named element (`params.ready`). For the
`stable` figures, replace the `params` of `delay0`, `delay500`, `delay1000`, `push` and
`back` with `{"settle": "stable"}` and leave the resets as they are. To measure with
APEX's own video, set `config.appium.evidence.video` to `true`, skip steps 2 and 4, and
pass the `device_video_*.mp4` files of the run's archive folder.

The tool reads one run. To pool several runs, as the published table does with
five, run it for each with `-json`, join their `samples` lists and take the
figures over the joined list. Keep those JSON files with the figures you publish;
the files behind the published table are not in the repository.

## What the columns mean

All times count from the moment the step's command was sent
(`sent_offset_ms` after the step's start).

| Column | Meaning |
| --- | --- |
| Shown in the video | The first frame in which at least 1% of the region differs from the last frame before the command |
| Still in the video | The last frame in which the region still moved: the end of an animation |
| UI time, Its resolution | `ui_ms` and `ui_resolution_ms` of the step |
| Error | UI time less **Shown in the video**. Above zero, APEX reported a later time than the video shows |
| P95 of its size | 95% of the errors are at most this large, whichever their sign |
| Left out | Steps that failed, were not timed, or whose region did not change before the next command |

## Its limits

- The clock shows when the app expects a frame to be displayed. What the display
  adds after that is not in the comparison.
- A result cannot be placed more exactly than one frame. The median time between
  two frames is printed above the table.
- Frames whose clock cannot be read are skipped and counted. If there are many,
  the figures mean little.
- A frame whose clock shows the same time as the frame before is dropped as
  "repeated". The app draws the clock on its main thread, while a navigation slide is
  drawn by the system: if a screen read holds up the main thread during a slide, the
  picture moves and the clock stands, and **Shown** and **Still** for that step can be
  late, which makes the error look smaller. How often that happens was not measured.
- It says nothing about a real iPad, Android or a device cloud. Each needs its
  own measurement.
