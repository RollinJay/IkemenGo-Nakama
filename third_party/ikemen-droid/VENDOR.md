# ikemen-droid in this repository

This folder holds the Android app that `build/build.sh Android` packages the game into. It's SDL's Java activity, with Jesuszilla's start-up, game folder picker, asset extraction and touch controls.

- Source: https://github.com/Jesuszilla/ikemen-droid, branch `main`
- Commit: dbc5cfb49b1fed1d4a732ff48b439dd684d54145 (2026-07-24)
- License: zlib, in `LICENSE.txt`, with the notices in `README.md`

`build/build.sh` copies this folder to `build/android-apk/ikemen-droid` (`ANDROID_APK_REPO`). It stages the engine's libraries and the game's assets in that copy, so building never changes this folder. `ANDROID_APK_REPO` can still name another checkout or a git URL.

## Local changes

- **`ControllerOverlay`:**
  - The on-screen buttons play as a controller named "IKEMEN Touch Controls", with no vendor or product ID and a fixed device ID. SDL keeps that name, so the game can recognise it, and the ID can't collide with a real device.
  - The buttons can be hidden, which also removes their controller.
  - Each button shows the glyph image the game writes for it, or its letter where there is none.
  - The game chooses which of the ten buttons show (`setButtonsShown`). Hidden grid buttons keep their place in the layout, and the shown ones in their row move right over the gaps; Start and Menu close up. Hidden buttons take no touches and are never a TV remote's targets. The game can also move Start into the grid, in a hidden button's place (`[Touch Controls] start.slot`), for a game whose Start is an attack. With `[Touch Controls] layout = grid` the grid drops its stagger: each punch sits straight above its kick, and Start, in the grid, stands apart on the right.
  - A TV remote can press the buttons (`navigationTargets`, `pressTarget`).
  - **Layouts** (`TouchPanels`, new): besides the classic staggered grid and the straight grid, four arcade panels from slagcoin.com's Japanese 8-button drawings (straight, vewlix, arch, staggered), all at one scale, alike both ways, at which every panel's whole drawing fits the screen's width and the bottom 45% of its height (so a button is the same size on each) (minimum sizes for the buttons and the d-pad), then the d-pad by the left edge and the eight buttons, as one block keeping the drawing's shape, by the right edge, at the heights the drawing gives them. The game sends the layout in bits 16 to 19 of 0x8003 and where each attack button sits on a panel in 0x8006 (`[Touch Controls] panel.top` / `panel.bottom`). Every layout places the buttons by moving and scaling them from their places in `virtual_controller.xml` (`applyLayout`), and touches follow what is drawn (`drawnRect`). The analog sticks hide on the panels.
  - **The player's layouts** (`TouchLayoutEditor`, new): opened by the game (0x8005, Options > Input Settings > Edit On-screen Buttons) or the settings button's Edit layout. A finger drags any button, the d-pad, Start or Menu; a pinch or Smaller/Bigger resizes the last one touched; Opacity fades them all. Save keeps the changes for that layout alone in the app's preferences (`touch_custom_<layout>`, `touch_alpha_<layout>`), Reset goes back to the layout's own places, Cancel or Back leaves. The buttons play nothing while it is open, a finger already down included, and the controls don't fade. Every element stays whole inside the screen's padded area (saved places too), and the bar of actions moves between the top and the bottom to keep off the element being moved. A layout change from the game closes it unsaved.
- **`TouchControls`** (new):
  - **Setting:** Automatic, Always show or Always hide, chosen from a small settings button. Automatic hides the buttons while a real controller is connected.
  - **Keyboard button:** shown while the game has a text box open and its keyboard is closed.
  - **TV remote:** never a controller (the engine sets `SDL_TV_REMOTE_AS_JOYSTICK` to 0). Its arrows move a highlight (`FocusRing`) between the buttons on the screen, the settings, keyboard and game folder buttons included. OK presses an on-screen button for as long as it's held (60 ms at least, so that a frame sees it), and clicks any other when it comes up. Keys from gamepads and full keyboards still reach the game.
- **`SDLActivity`:**
  - **From the game:** it handles commands 0x8001 (a text box opened or closed), 0x8002 (the glyph images changed) and 0x8003 (the buttons to show, one bit each, and the layout, remembered for the next start), 0x8005 (open the layout editor) and 0x8006 (the attack buttons' places on a panel, remembered too) in `onUnhandledMessage`. 0x8004 is left to iOS.
  - **To the game:** it calls `nativeShowKeyboard`, and `nativeSetKeyboardCover` with how much of the game's surface the on-screen keyboard covers; the game draws itself above it. SDL's text field sits at the top of the screen, so that Android doesn't pan the window instead.
  - **Keys:** `dispatchKeyEvent` hands a TV remote's arrows and OK to `TouchControls.onRemoteKey` first. A remote's key, like a touch, shows the faded controls again (`showControls`).
  - **Full screen:** the game always fills the screen edge to edge, display cutouts included, with the system bars hidden; a swipe shows them for a moment over the game (`applyImmersive`, with `WindowInsetsController` on Android 11 and later and the immersive sticky flags before). It is applied again on resume and focus, and whatever window style the game asks for. While the bars are shown for good, the on-screen buttons keep clear of them.
  - **Text field:** SDL's `DummyEdit` lives in a layer of its own (`mTextLayout`), which the 5 s fade of the controls leaves alone, and asks the keyboard for no suggestions or corrections.
- **Game folder** (`GameFolder`, new, and `SDLActivity.resolveGameFolder`):
  - The app finds the game folder by the `ikemen-game.json` at its root (`{"id": "hdbz", "name": "Hyper DBZ", "build": "HDBZNakama2"}`; `id` required), in the storage's root, `Download` and `Documents`, an SD card's root and `Download`, and the app's own folder, up to three folders down (so a zip unpacked in `Download` is found). Exactly one found: the game starts there with no picker. None, or several it can't tell apart: the folder picker. The folder used last comes first while it's still there, except the app's own folder when it was only the fallback (no marker in it): then, with storage access, a marked folder copied over since wins. Each place searched looks at 4000 folders at most, on its own budget. *Select Game Folder* still picks one by hand.
  - A build's default, `assets/game-folder.json` (`build.sh`'s `GAME_FOLDER_CONFIG`): `id` keeps only that game's folders, `build` prefers that release, `folders` names folders to accept without a marker (with a `data` folder) and the order to prefer them in. Several left: the one whose `external/script` equals the APK's.
  - Storage access is asked once, before the search: Android 11 and later's *All files access* screen, or Android 6 to 10's storage permission (`WRITE_EXTERNAL_STORAGE` now up to Android 10, for its legacy storage). Refused: a dialog offers to ask again or to play from the app's own folder.
  - **Asked twice, fixed:** `onCreate` opened the picker when access was already given, and `onResume` opened it again whenever access was given and no folder was saved, so a second picker stacked on the first. Also, a first pick counted as a folder change (`mBasePath` is `""`, not `null`), which killed and restarted the app, and cancelling a change restarted it too. Now only `resolveGameFolder` opens the picker or the permission screen, never while one is open (kept across Android stopping the app, `onSaveInstanceState`), and the app restarts only when a running game's folder really changes. With no folder picker on the device (some TVs), the marker is the way in.
  - Tests: `tests/run-tests.sh` (plain JDK).
- **`AssetExtractor`:**
  - It always replaces `external/script`.
  - Any other file the folder already has, it replaces only if it wrote that file itself and the file is unchanged since; it keeps that record in `save/.ikemen-droid-assets`. A game's own `select.def`, `fight.def`, glyphs, server list and mods therefore stay.
- **Resources:**
  - `round_button.xml` moves from `drawable-v24` to `drawable`, so that Android 5 and 6 can load the layout.
  - New: the settings and keyboard icons, their strings, and an Android TV banner.
- **Manifest:** a `LEANBACK_LAUNCHER` entry and the banner, with the leanback feature not required.
