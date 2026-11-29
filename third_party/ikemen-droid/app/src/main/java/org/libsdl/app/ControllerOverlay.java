package org.libsdl.app;

import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Canvas;
import android.graphics.ColorFilter;
import android.graphics.Paint;
import android.graphics.PixelFormat;
import android.graphics.Rect;
import android.graphics.RectF;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.LayerDrawable;
import android.view.InputDevice;
import android.view.LayoutInflater;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.RelativeLayout;

import org.ikemen_engine.ikemen_go.R;

import java.io.File;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;

public class ControllerOverlay extends RelativeLayout {
    // The controller the buttons play as. The game recognises it by its name
    // (touchControlsName in src/system_sdl.go); without a vendor and product
    // ID, SDL keeps that name and maps its buttons from their mask. Its device
    // ID is one no real device has.
    static final String DEVICE_NAME = "IKEMEN Touch Controls";
    private static final int virtualDeviceId = 0x49444D00;

    // The buttons whose images the game writes as <name>.png, with the text
    // and background they have without one.
    private static final String[] GLYPH_NAMES = {"a", "b", "c", "x", "y", "z", "d", "w", "start", "menu", "up", "down", "left", "right"};
    private static final int[] GLYPH_VIEWS = {R.id.btn_a, R.id.btn_b, R.id.btn_c, R.id.btn_x, R.id.btn_y, R.id.btn_z, R.id.btn_d, R.id.btn_w,
            R.id.btn_start, R.id.btn_back, R.id.dp_up, R.id.dp_down, R.id.dp_left, R.id.dp_right};
    // The buttons a TV remote can press (TouchControls), with the input each
    // plays, as in getButtonsAt: a pad button's key code, or 4000 plus a
    // trigger's axis. The arrows play the hat; the analog sticks are left out.
    private static final int[] REMOTE_VIEWS = {R.id.btn_a, R.id.btn_b, R.id.btn_c, R.id.btn_x, R.id.btn_y, R.id.btn_z,
            R.id.btn_d, R.id.btn_w, R.id.btn_start, R.id.btn_back};
    private static final int[] REMOTE_CODES = {96, 97, 4005, 99, 100, 103, 102, 4004, 108, 109};
    private static final int[] ARROW_VIEWS = {R.id.dp_up, R.id.dp_down, R.id.dp_left, R.id.dp_right};
    // The buttons the game can hide are REMOTE_VIEWS, button i being bit i
    // of the set it sends (touchButtonTokens in src/touch_glyphs.go).
    static final int ALL_BUTTONS = (1 << 10) - 1;
    // The columns of the button grid, right to left, each a punch over its
    // kick, by index in REMOTE_VIEWS: w over d, z over c (the heavies), y
    // over b (the mediums), x over a (the lights). In the classic and grid
    // layouts a column moves right over the gap only while both its buttons
    // are hidden (and Start is not in its place); a column with one button
    // shown keeps it in its row (shownColumns). A hidden button keeps its
    // place in the layout, since others are placed from it. The other
    // layouts move and scale the buttons from these places (applyLayout).
    // src/touch_parity_test.go's appColumns follows this.
    private static final int[][] GRID_COLUMNS = {{7, 6}, {5, 2}, {4, 1}, {3, 0}};
    private int shownButtons = ALL_BUTTONS;
    // The grid button whose place Start takes (an index in REMOTE_VIEWS),
    // or -1 while Start sits beside Menu, where startParent holds it.
    private int startSlot = -1;
    private ViewGroup startParent;
    private int startIndex;
    private ViewGroup.LayoutParams startParams;
    // The grid layout (set by the game): the columns in two straight rows,
    // Start, in the grid, in its button's place. Otherwise the grid keeps
    // the layout file's arched columns, saved in arcadeParams.
    static final int LAYOUT_GRID = 1 << 14;
    // The analog sticks show (set by the game: On-screen Sticks, bit 15 of
    // the set, touchSticks in src/touch_glyphs.go), never on a panel. Off,
    // as by default, they are hidden and take no touches.
    static final int STICKS = 1 << 15;
    private boolean sticksShown;
    private boolean gridLayout;
    private RelativeLayout.LayoutParams[] arcadeParams;
    // The layout (TouchPanels: classic, grid or an arcade panel), from bits
    // 16 to 19 of the set the game sends, and where on a panel each button
    // sits (TouchPanels.DEFAULT_MAP), from its panel message.
    private int layout = TouchPanels.CLASSIC;
    private int panelMap = TouchPanels.DEFAULT_MAP;
    // What the player can move, resize and fade (TouchLayoutEditor), and the
    // names the preferences keep them by (TouchPanels.Custom).
    static final int[] EDIT_VIEWS = {R.id.dpad_container, R.id.btn_a, R.id.btn_b, R.id.btn_c, R.id.btn_x, R.id.btn_y,
            R.id.btn_z, R.id.btn_d, R.id.btn_w, R.id.btn_start, R.id.btn_back};
    static final String[] EDIT_NAMES = {"dpad", "a", "b", "c", "x", "y", "z", "d", "w", "start", "menu"};
    // Each element's place in the layout, {centre x, centre y, size} in this
    // view's pixels, before the player's changes (custom) move it.
    private final float[][] layoutPlace = new float[EDIT_VIEWS.length][];
    private SharedPreferences prefs;
    private TouchPanels.Custom custom = new TouchPanels.Custom(EDIT_VIEWS.length);
    private boolean editing;
    private final Map<Integer, CharSequence> plainText = new HashMap<>();
    private final Map<Integer, Drawable> plainBackground = new HashMap<>();
    private int hatX, hatY = 0;
    private final Map<Integer, Set<Integer>> pointerStates = new HashMap<>(); // PointerID -> Keycode/Axis
    private boolean isInitialized = false;

    public static int getPhysicalJoystickCount() {
        int count = 0;
        int[] deviceIds = InputDevice.getDeviceIds();
        for (int id : deviceIds) {
            InputDevice dev = InputDevice.getDevice(id);
            // Check if the device is a physical joystick or gamepad
            // OLD LOGIC: Checked only flags (Let sensors through)
            // NEW LOGIC: Checks isRealGamepad (Stricter filtering by querying for buttons)
            if (isRealGamepad(dev)) {
                count++;
            }
        }
        return count;
    }

    // Helper to distinguish real controllers from "Ghost" sensors
    static boolean isRealGamepad(InputDevice device) {
        if (device == null) return false;

        int sources = device.getSources();
        boolean isJoystick = ((sources & InputDevice.SOURCE_JOYSTICK) == InputDevice.SOURCE_JOYSTICK) ||
                ((sources & InputDevice.SOURCE_GAMEPAD) == InputDevice.SOURCE_GAMEPAD);

        // Must identify as joystick/gamepad
        if (!isJoystick) return false;

        // Ignore virtual devices (optional, prevents software loopbacks)
        if (device.isVirtual()) return false;

        // Ghost filter, does it have actual buttons?
        // Sensors report as Joysticks but have NO buttons.
        // Real gamepads always have at least one of these.
        int[] keysToCheck = {
                android.view.KeyEvent.KEYCODE_BUTTON_A,
                android.view.KeyEvent.KEYCODE_BUTTON_B,
                android.view.KeyEvent.KEYCODE_BUTTON_X,
                android.view.KeyEvent.KEYCODE_BUTTON_Y,
                android.view.KeyEvent.KEYCODE_BUTTON_START,
                android.view.KeyEvent.KEYCODE_BUTTON_SELECT,
        };

        boolean[] hasKeys = device.hasKeys(keysToCheck);
        for (boolean exists : hasKeys) {
            if (exists) return true; // It has any of these buttons, it's a real gamepad
        }

        return false; // No buttons, its a sensor, ignore it
    }

    @Override
    public boolean onInterceptTouchEvent(MotionEvent ev) {
        if (!isInitialized) {
            initializeVirtualController();
            isInitialized = true;
        }
        return true;
    }

    private int leftJoyPointerId = -1;
    private int rightJoyPointerId = -1;

    @Override
    public boolean onTouchEvent(MotionEvent event) {
        if (editing) {
            // A finger already down when the editor opened still reaches
            // this view, not the editor: it plays nothing, and whatever it
            // pressed again since is let go.
            if (!pointerStates.isEmpty() || hatX != 0 || hatY != 0 || leftJoyPointerId != -1 || rightJoyPointerId != -1) {
                releaseAll();
            }
            return true;
        }
        int action = event.getActionMasked();
        int index = event.getActionIndex();
        int pId = event.getPointerId(index);

        // Get raw coordinates for global hit detection
        float x = event.getX(index);
        float y = event.getY(index);

        if (action == MotionEvent.ACTION_DOWN || action == MotionEvent.ACTION_POINTER_DOWN) {
            // Check Joysticks first
            if (isViewAtLocation(findViewById(R.id.left_analog), x, y)) {
                leftJoyPointerId = pId;
            } else if (isViewAtLocation(findViewById(R.id.right_analog), x, y)) {
                rightJoyPointerId = pId;
            } else {
                // If not a stick, it's a button/dpad
                updatePointer(pId, getButtonsAt(x, y));
            }
        } else if (action == MotionEvent.ACTION_MOVE) {
            for (int i = 0; i < event.getPointerCount(); i++) {
                int movePId = event.getPointerId(i); // The stable ID

                // Get coordinates specifically for THIS pointer index
                float mx = event.getX(i);
                float my = event.getY(i);

                if (movePId == leftJoyPointerId) {
                    moveJoystick(findViewById(R.id.left_analog), mx, my);
                } else if (movePId == rightJoyPointerId) {
                    moveJoystick(findViewById(R.id.right_analog), mx, my);
                } else {
                    Set<Integer> currentButtons = getButtonsAt(mx, my);
                    Set<Integer> lastButtons = pointerStates.get(movePId);

                    // If the sets are different, update the physical state
                    if (!currentButtons.equals(lastButtons)) {
                        updatePointer(movePId, currentButtons);
                    }
                }
            }
        } else if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_POINTER_UP || action == MotionEvent.ACTION_CANCEL) {
            if (pId == leftJoyPointerId) {
                resetJoystick(findViewById(R.id.left_analog));
                leftJoyPointerId = -1;
            } else if (pId == rightJoyPointerId) {
                resetJoystick(findViewById(R.id.right_analog));
                rightJoyPointerId = -1;
            } else {
                releasePointer(pId);
            }
        }

        updateDpadState(event);
        return true;
    }

    // A finger on stick v moved to x, y. A stick hidden since the finger
    // went down (On-screen Sticks turned off, or a panel) stays centred, as
    // setButtonsShown left it, the finger still its own, as on iOS.
    private void moveJoystick(View v, float x, float y) {
        if (v != null && v.getVisibility() == View.VISIBLE) {
            updateJoystickLogic(v, x, y);
        }
    }

    private void updateJoystickLogic(View v, float x, float y) {
        if (!(v instanceof JoystickOverlay)) return;
        JoystickOverlay joy = (JoystickOverlay) v;

        // LOCAL CENTER CALCULATION
        float centerX = v.getLeft() + (v.getWidth() / 2f);
        float centerY = v.getTop() + (v.getHeight() / 2f);
        float radius = v.getWidth() / 3f;

        float dx = x - centerX;
        float dy = y - centerY;
        float distance = (float) Math.sqrt(dx * dx + dy * dy);

        if (distance > radius) {
            dx = (dx / distance) * radius;
            dy = (dy / distance) * radius;
        }

        joy.updateVisualPos((v.getWidth()/2f) + dx, (v.getHeight()/2f) + dy);
        joy.sendToSDL(dx / radius, dy / radius);
    }

    private void resetJoystick(View v) {
        if (!(v instanceof JoystickOverlay)) return;
        JoystickOverlay joy = (JoystickOverlay) v;
        joy.updateVisualPos(v.getWidth()/2f, v.getHeight()/2f);
        joy.sendToSDL(0, 0);
    }

    private void updatePointer(int pointerId, Set<Integer> newCodes) {
        Set<Integer> oldCodes = pointerStates.get(pointerId);
        if (oldCodes == null) oldCodes = new HashSet<>();
        // Find buttons that were RELEASED (in old set, not in new)
        for (Integer oldCode : oldCodes) {
            if (!newCodes.contains(oldCode)) {
                handleInput(oldCode, false);
            }
        }
        // Find buttons that were PRESSED (in new set, not in old)
        for (Integer newCode : newCodes) {
            if (!oldCodes.contains(newCode)) {
                handleInput(newCode, true);
            }
        }
        // Save the new state for this finger
        pointerStates.put(pointerId, newCodes);
    }

    private void releasePointer(int pointerId) {
        Set<Integer> lastCodes = pointerStates.remove(pointerId);
        if (lastCodes != null) {
            for (Integer code : lastCodes) {
                handleInput(code, false);
            }
        }
    }

    private void handleInput(final int code, boolean pressed) {
        if (code == -1) return;

        if (code >= 4000) { // TRIGGERS
            int axis = code - 4000;
            SDLControllerManager.onNativeJoy(virtualDeviceId, axis, pressed ? 1.0f : 0.0f);
        }
        else if (code >= 1000) {
            // D-PAD visuals only (Logic remains in updateDpadState)
        }
        else { // STANDARD BUTTONS
            if (pressed) {
                SDLControllerManager.onNativeHat(virtualDeviceId, 0, hatX, hatY);
                int result = SDLControllerManager.onNativePadDown(virtualDeviceId, code);
                if (result < 0) {
                    android.util.Log.e("SDL", "INPUT FAILURE: Device " + virtualDeviceId + " rejected button " + code);
                }
            } else {
                SDLControllerManager.onNativePadUp(virtualDeviceId, code);
            }
        }

        // Always update visuals
        updateButtonVisual(code, pressed);
    }

    private void updateButtonVisual(int code, boolean pressed) {
        int viewId = -1;
        switch (code) {
            case 96:  viewId = R.id.btn_a; break;
            case 97:  viewId = R.id.btn_b; break;
            case 99:  viewId = R.id.btn_x; break;
            case 100: viewId = R.id.btn_y; break;
            case 102: viewId = R.id.btn_d; break;
            case 103: viewId = R.id.btn_z; break;
            case 108: viewId = R.id.btn_start; break;
            case 109: viewId = R.id.btn_back; break;
            case 1001: viewId = R.id.dp_up; break;
            case 1002: viewId = R.id.dp_down; break;
            case 1003: viewId = R.id.dp_left; break;
            case 1004: viewId = R.id.dp_right; break;
//            case 1005: viewId = R.id.dp_upleft; break;
//            case 1006: viewId = R.id.dp_downright; break;
//            case 1007: viewId = R.id.dp_downleft; break;
//            case 1008: viewId = R.id.dp_upright; break;
            case 4004: viewId = R.id.btn_w; break;
            case 4005: viewId = R.id.btn_c; break;
        }

        if (viewId != -1) {
            View v = findViewById(viewId);
            if (v != null) v.setPressed(pressed);
        }
    }

    private void updateDpadState(MotionEvent event) {
        int newX = 0, newY = 0;
        int action = event.getActionMasked();

        if (action != MotionEvent.ACTION_UP && action != MotionEvent.ACTION_CANCEL) {
            View container = findViewById(R.id.dpad_container);
            if (container == null) return;

            // Where the player's layout draws it, in this view's coordinates
            // as event.getX() is.
            RectF drawn = drawnRect(container);
            float centerX = drawn.centerX();
            float centerY = drawn.centerY();
            float radius = drawn.width() / 2f;

            for (int i = 0; i < event.getPointerCount(); i++) {
                if (action == MotionEvent.ACTION_POINTER_UP && i == event.getActionIndex()) continue;

                float x = event.getX(i);
                float y = event.getY(i);

                // Calculate distance from center (Pythagoras)
                float dx = x - centerX;
                float dy = y - centerY;
                float distance = (float) Math.sqrt(dx * dx + dy * dy);

                // Only process if the finger is actually touching the D-Pad area
                // (with  a small "deadzone" in the middle so neutral is easy to hit)
                if (distance > (radius * 0.2f) && distance < (radius * 1.5f)) {
                    // Calculate angle in degrees (0 to 360)
                    double angle = Math.toDegrees(Math.atan2(dy, dx));
                    if (angle < 0) angle += 360;

                    // Map angle to 8 directions with wider diagonals
                    // Cardinals get 30 degrees, Diagonals get 60 degrees
                    if (angle >= 345 || angle < 15)        newX = 1;  // Right (Narrower)
                    else if (angle >= 15  && angle < 75)   { newX = 1; newY = 1; }   // Down-Right (Wider)
                    else if (angle >= 75  && angle < 105)  newY = 1; // Down
                    else if (angle >= 105 && angle < 165)  { newX = -1; newY = 1; }  // Down-Left
                    else if (angle >= 165 && angle < 195)  newX = -1; // Left
                    else if (angle >= 195 && angle < 255)  { newX = -1; newY = -1; } // Up-Left
                    else if (angle >= 255 && angle < 285)  newY = -1; // Up
                    else if (angle >= 285 && angle < 345)  { newX = 1; newY = -1; }  // Up-Right

                    // Map angle to 8 directions
//                    if (angle >= 337.5 || angle < 22.5)   newX = 1;  // Right
//                    else if (angle >= 22.5  && angle < 67.5)  { newX = 1; newY = 1; }   // Down-Right
//                    else if (angle >= 67.5  && angle < 112.5) newY = 1; // Down
//                    else if (angle >= 112.5 && angle < 157.5) { newX = -1; newY = 1; }  // Down-Left
//                    else if (angle >= 157.5 && angle < 202.5) newX = -1; // Left
//                    else if (angle >= 202.5 && angle < 247.5) { newX = -1; newY = -1; } // Up-Left
//                    else if (angle >= 247.5 && angle < 292.5) newY = -1; // Up
//                    else if (angle >= 292.5 && angle < 337.5) { newX = 1; newY = -1; }  // Up-Right

                    break; // One finger is enough for the D-pad
                }
            }
        }

        if (newX != hatX || newY != hatY) {
            hatX = newX;
            hatY = newY;
            SDLControllerManager.onNativeHat(virtualDeviceId, 0, hatX, hatY);
            updateDpadVisual(hatX, hatY);
        }
    }

    private int dpToPx(int dp) {
        float density = getContext().getResources().getDisplayMetrics().density;
        return Math.round((float) dp * density);
    }

    private Set<Integer> getButtonsAt(float x, float y) {
        Set<Integer> detectedButtons = new HashSet<>();

        // Define a "padding" factor in pixels. This allows the thumb to trigger
        // two buttons if it's in the gap between them.
        int padding = dpToPx(16);

        checkAndAdd(detectedButtons, R.id.btn_a, 96, x, y, padding);
        checkAndAdd(detectedButtons, R.id.btn_b, 97, x, y, padding);
        checkAndAdd(detectedButtons, R.id.btn_x, 99, x, y, padding);
        checkAndAdd(detectedButtons, R.id.btn_y, 100, x, y, padding);
        checkAndAdd(detectedButtons, R.id.btn_d, 102, x,y, padding);
        checkAndAdd(detectedButtons, R.id.btn_z, 103, x,y, padding);
        checkAndAdd(detectedButtons, R.id.btn_w, 4004, x,y, padding);
        checkAndAdd(detectedButtons, R.id.btn_c, 4005, x,y, padding);
        checkAndAdd(detectedButtons, R.id.btn_start, 108, x,y, padding);
        checkAndAdd(detectedButtons, R.id.btn_back, 109, x,y, padding);

        return detectedButtons;
    }

    private void checkAndAdd(Set<Integer> set, int viewId, int code, float x, float y, int pad) {
        View v = findViewById(viewId);
        if (v == null || v.getVisibility() != View.VISIBLE) return;

        // Where it is drawn, moved and resized as the layout says, with padding
        RectF drawn = drawnRect(v);
        float left   = drawn.left - pad;
        float top    = drawn.top - pad;
        float right  = drawn.right + pad;
        float bottom = drawn.bottom + pad;

        // Add if in region + padding
        if (x >= left && x <= right && y >= top && y <= bottom) {
            set.add(code);
        }
    }

    private void updateDpadVisual(int hX, int hY) {
        findViewById(R.id.dp_up).setPressed(hY == -1);
        findViewById(R.id.dp_down).setPressed(hY == 1);
        findViewById(R.id.dp_left).setPressed(hX == -1);
        findViewById(R.id.dp_right).setPressed(hX == 1);
    }

    // Helper to check if a finger is inside a specific button's area
    private boolean isViewAtLocation(View v, float x, float y) {
        if (v == null || v.getVisibility() != View.VISIBLE) return false;
        return drawnRect(v).contains(x, y);
    }

    /**
     * Where v is drawn in this view's coordinates: its place in the layout
     * file, moved by its translation and scaled about its centre (the
     * layouts and the player's changes move and resize the buttons so).
     */
    RectF drawnRect(View v) {
        float x = 0, y = 0;
        for (View p = v; p != null && p != this; p = p.getParent() instanceof View ? (View) p.getParent() : null) {
            x += p.getLeft() + p.getTranslationX();
            y += p.getTop() + p.getTranslationY();
        }
        float w = v.getWidth(), h = v.getHeight();
        float cx = x + w / 2f, cy = y + h / 2f;
        float hw = w * v.getScaleX() / 2f, hh = h * v.getScaleY() / 2f;
        return new RectF(cx - hw, cy - hh, cx + hw, cy + hh);
    }

    // v's centre in this view's coordinates, as the layout file places it.
    private float[] fileCentre(View v) {
        float x = 0, y = 0;
        for (View p = v; p != null && p != this; p = p.getParent() instanceof View ? (View) p.getParent() : null) {
            x += p.getLeft();
            y += p.getTop();
        }
        return new float[] {x + v.getWidth() / 2f, y + v.getHeight() / 2f};
    }

    public ControllerOverlay(Context context) {
        super(context);
        this.setClickable(true);
        this.setFocusable(true);
        this.setEnabled(true);
        this.setMotionEventSplittingEnabled(true);

        // Inflate the buttons
        LayoutInflater inflater = LayoutInflater.from(context);
        View vc = inflater.inflate(R.layout.virtual_controller, this, true);
        disableAllTouches(vc);
        setClipChildren(false);
        setClipToPadding(false);
    }

    private void disableAllTouches(View v) {
        v.setClickable(false);
        v.setFocusable(false);
        if (v instanceof ViewGroup) {
            ViewGroup vg = (ViewGroup) v;
            // The layouts move buttons out of the groups the layout file
            // puts them in (applyLayout): they draw wherever they go.
            vg.setClipChildren(false);
            vg.setClipToPadding(false);
            for (int i = 0; i < vg.getChildCount(); i++) {
                disableAllTouches(vg.getChildAt(i));
            }
        }
    }

    public void initializeVirtualController() {
        android.util.Log.i("ControllerOverlay", "DEBUG: initializing virtual joystick...");
        pointerStates.clear();
        hatX = 0;
        hatY = 0;
        android.util.Log.i("ControllerOverlay", String.format("DEBUG: virtualDeviceID = %d", virtualDeviceId));
        SDLControllerManager.nativeRemoveJoystick(virtualDeviceId);
        ensureJoystickAlive();
        // Initialize the joysticks
        JoystickOverlay ls = findViewById(R.id.left_analog);
        ls.setAttrs(virtualDeviceId, 0, 1);

        JoystickOverlay rs = findViewById(R.id.right_analog);
        rs.setAttrs(virtualDeviceId, 2, 3);

        for (int i = 0; i < 6; i++) {
            SDLControllerManager.onNativeJoy(virtualDeviceId, i, 0.00390625f);
            SDLControllerManager.onNativeJoy(virtualDeviceId, i, 0.0f);
        }
        SDLControllerManager.onNativeHat(virtualDeviceId, 0, 0, 0);
        android.util.Log.i("ControllerOverlay", "DEBUG: virtual joystick initialized!");
        isInitialized = true;
    }

    private int ensureJoystickAlive() {
        return SDLControllerManager.nativeAddJoystick(virtualDeviceId, DEVICE_NAME, DEVICE_NAME, 0, 0, false, 0xFFF, 6, 0x3F, 1, 0);
    }

    /**
     * Shows or hides the buttons. Hidden, their controller goes, so that a
     * real one takes its player; the next touch after they show again brings
     * it back.
     */
    public void setShown(boolean shown) {
        if (shown) {
            setVisibility(View.VISIBLE);
            return;
        }
        setVisibility(View.GONE);
        pointerStates.clear();
        leftJoyPointerId = -1;
        rightJoyPointerId = -1;
        hatX = 0;
        hatY = 0;
        if (isInitialized) {
            SDLControllerManager.nativeRemoveJoystick(virtualDeviceId);
            isInitialized = false;
        }
    }

    /**
     * Shows the buttons in set (bit i for REMOTE_VIEWS[i]) and hides the
     * others, letting go of any a finger holds. Start and Menu, centred
     * together, close up; in the classic and grid layouts, a column whose
     * buttons are both hidden makes way for those left of it (shownColumns).
     * The analog sticks show only with STICKS.
     */
    public void setButtonsShown(int set) {
        int slot = ((set >> 10) & 0xF) - 1;
        // The layout, or from a game that sends none, the grid bit.
        int newLayout = (set >>> 16) & 0xF;
        if (newLayout == 0) {
            newLayout = (set & LAYOUT_GRID) != 0 ? TouchPanels.GRID : TouchPanels.CLASSIC;
        } else if (newLayout > TouchPanels.STAGGERED) {
            newLayout = TouchPanels.CLASSIC;
        }
        boolean grid = newLayout == TouchPanels.GRID;
        boolean sticksOn = (set & STICKS) != 0;
        set &= ALL_BUTTONS;
        if (slot >= 8 || (set & (1 << slot)) != 0 || (set & (1 << 8)) == 0) {
            slot = -1;
        }
        if (set == shownButtons && slot == startSlot && newLayout == layout && sticksOn == sticksShown) {
            return;
        }
        shownButtons = set;
        sticksShown = sticksOn;
        gridLayout = grid;
        if (newLayout != layout) {
            layout = newLayout;
            reloadCustom();
        }
        // The analog sticks only when the game asks for them, and never on
        // a panel, where its buttons go. Hidden, one a finger holds is
        // centred, and that finger stays on it, playing nothing and pressing
        // no button, until it lifts (moveJoystick), as on iOS.
        int sticks = sticksShown && !TouchPanels.isPanel(layout) ? View.VISIBLE : View.INVISIBLE;
        findViewById(R.id.left_analog).setVisibility(sticks);
        findViewById(R.id.right_analog).setVisibility(sticks);
        if (sticks != View.VISIBLE) {
            if (leftJoyPointerId != -1) {
                resetJoystick(findViewById(R.id.left_analog));
            }
            if (rightJoyPointerId != -1) {
                resetJoystick(findViewById(R.id.right_analog));
            }
        }
        placeStart(slot);
        for (int i = 0; i < REMOTE_VIEWS.length; i++) {
            View v = findViewById(REMOTE_VIEWS[i]);
            if (v == null) continue;
            boolean show = (set & (1 << i)) != 0;
            if (!show) {
                releaseCode(REMOTE_CODES[i]);
                v.setPressed(false);
            }
            boolean inGrid = REMOTE_VIEWS[i] != R.id.btn_start && REMOTE_VIEWS[i] != R.id.btn_back;
            v.setVisibility(show ? View.VISIBLE : inGrid ? View.INVISIBLE : View.GONE);
        }
        arrangeGrid();
        // onLayout places them (applyLayout).
        requestLayout();
    }

    // Lays the grid out as gridLayout says (see LAYOUT_GRID).
    private void arrangeGrid() {
        if (arcadeParams == null) {
            arcadeParams = new RelativeLayout.LayoutParams[8];
            for (int i = 0; i < 8; i++) {
                arcadeParams[i] = new RelativeLayout.LayoutParams((RelativeLayout.LayoutParams) findViewById(REMOTE_VIEWS[i]).getLayoutParams());
            }
        }
        View start = findViewById(R.id.btn_start);
        if (!gridLayout) {
            // Classic: the layout file's places; closeGaps closes the gaps.
            for (int i = 0; i < 8; i++) {
                findViewById(REMOTE_VIEWS[i]).setLayoutParams(new RelativeLayout.LayoutParams(arcadeParams[i]));
            }
        } else {
            // Grid: the shown columns from the right, each punch straight
            // over its kick; the hidden columns after them, out of the way.
            int size = dpToPx(55), gap = dpToPx(6), top = dpToPx(20);
            int[] places = shownColumns();
            int next = 0; // the first place after the shown columns
            for (int p : places) {
                if (p >= 0) next++;
            }
            for (int c = 0; c < GRID_COLUMNS.length; c++) {
                int place = places[c] >= 0 ? places[c] : next++;
                int right = place * (size + gap);
                findViewById(REMOTE_VIEWS[GRID_COLUMNS[c][0]]).setLayoutParams(gridParams(size, right, top));
                findViewById(REMOTE_VIEWS[GRID_COLUMNS[c][1]]).setLayoutParams(gridParams(size, right, top + size + gap));
            }
        }
        // Start, in the grid, exactly where its hidden button is (in the
        // classic layout, closeGaps then moves it with that button's column).
        if (startSlot >= 0 && start != null) {
            View place = findViewById(REMOTE_VIEWS[startSlot]);
            RelativeLayout.LayoutParams params = new RelativeLayout.LayoutParams(place.getLayoutParams().width, place.getLayoutParams().height);
            params.addRule(RelativeLayout.ALIGN_LEFT, REMOTE_VIEWS[startSlot]);
            params.addRule(RelativeLayout.ALIGN_TOP, REMOTE_VIEWS[startSlot]);
            start.setLayoutParams(params);
        }
    }

    /**
     * Each of GRID_COLUMNS' place, counting from the right, in the classic
     * and grid layouts, or -1 for a column hidden: one is shown while either
     * of its buttons shows, or Start takes one's place. The shown ones keep
     * their order in the rightmost places.
     */
    private int[] shownColumns() {
        int[] places = new int[GRID_COLUMNS.length];
        int place = 0;
        for (int c = 0; c < GRID_COLUMNS.length; c++) {
            boolean shown = false;
            for (int b : GRID_COLUMNS[c]) {
                shown |= (shownButtons & (1 << b)) != 0 || b == startSlot;
            }
            places[c] = shown ? place++ : -1;
        }
        return places;
    }

    private RelativeLayout.LayoutParams gridParams(int size, int right, int top) {
        RelativeLayout.LayoutParams params = new RelativeLayout.LayoutParams(size, size);
        params.addRule(RelativeLayout.ALIGN_PARENT_RIGHT);
        params.addRule(RelativeLayout.ALIGN_PARENT_TOP);
        params.rightMargin = right;
        params.topMargin = top;
        return params;
    }

    // Moves Start into the grid, over the hidden button REMOTE_VIEWS[slot],
    // or back beside Menu for -1.
    private void placeStart(int slot) {
        if (slot == startSlot) {
            return;
        }
        View start = findViewById(R.id.btn_start);
        if (start == null) {
            return;
        }
        if (startParent == null) {
            startParent = (ViewGroup) start.getParent();
            startIndex = startParent.indexOfChild(start);
            startParams = start.getLayoutParams();
        }
        ((ViewGroup) start.getParent()).removeView(start);
        start.setTranslationX(0);
        start.setTranslationY(0);
        if (slot < 0) {
            startParent.addView(start, startIndex, startParams);
        } else {
            View place = findViewById(REMOTE_VIEWS[slot]);
            RelativeLayout.LayoutParams params = new RelativeLayout.LayoutParams(place.getLayoutParams().width, place.getLayoutParams().height);
            params.addRule(RelativeLayout.ALIGN_LEFT, REMOTE_VIEWS[slot]);
            params.addRule(RelativeLayout.ALIGN_TOP, REMOTE_VIEWS[slot]);
            ((ViewGroup) findViewById(R.id.button_grid)).addView(start, params);
        }
        startSlot = slot;
    }

    // Lets go of code wherever a finger holds it.
    private void releaseCode(int code) {
        for (Set<Integer> codes : pointerStates.values()) {
            if (codes.remove(code)) {
                handleInput(code, false);
            }
        }
    }

    @Override
    protected void onLayout(boolean changed, int l, int t, int r, int b) {
        super.onLayout(changed, l, t, r, b);
        applyLayout();
    }

    /**
     * Places every element where the layout puts it (layoutPlace), then
     * where the player moved it (custom), by moving and scaling it from its
     * place in the layout file, and fades them as the player chose.
     */
    void applyLayout() {
        int w = getWidth(), h = getHeight();
        if (w == 0 || h == 0) {
            return;
        }
        for (int i = 0; i < EDIT_VIEWS.length; i++) {
            View v = findViewById(EDIT_VIEWS[i]);
            // Start and Menu, gone, have no size.
            if (v == null || v.getWidth() == 0) {
                layoutPlace[i] = null;
                continue;
            }
            float[] c = fileCentre(v);
            layoutPlace[i] = new float[] {c[0], c[1], v.getWidth()};
        }
        if (TouchPanels.isPanel(layout)) {
            placePanel(w, h);
        } else if (!gridLayout) {
            closeGaps();
        }
        for (int i = 0; i < EDIT_VIEWS.length; i++) {
            View v = findViewById(EDIT_VIEWS[i]);
            float[] place = layoutPlace[i];
            // placePanel places Start and Menu even while they are gone,
            // with no size to scale from.
            if (v == null || place == null || v.getWidth() == 0) continue;
            float[] own = custom.pos[i];
            float cx = place[0], cy = place[1], size = place[2];
            float scale = size / v.getWidth();
            if (own != null) {
                size *= own[2];
                scale = size / v.getWidth();
                // Wherever the player put it, or a saved place puts it on
                // this screen, it stays whole inside the padded area.
                float[] k = clampCentre(own[0] * w, own[1] * h, size / 2f, v.getHeight() * scale / 2f);
                cx = k[0];
                cy = k[1];
            }
            float[] c = fileCentre(v);
            v.setTranslationX(cx - c[0]);
            v.setTranslationY(cy - c[1]);
            v.setScaleX(scale);
            v.setScaleY(scale);
            v.setAlpha(custom.alpha);
        }
    }

    /**
     * cx, cy moved as little as it takes for a rectangle reaching hw and hh
     * from it to stay inside this view less its padding (the system bars and
     * cutouts); centred in the area where that is too small.
     */
    float[] clampCentre(float cx, float cy, float hw, float hh) {
        float l = getPaddingLeft() + hw, r = getWidth() - getPaddingRight() - hw;
        float t = getPaddingTop() + hh, b = getHeight() - getPaddingBottom() - hh;
        return new float[] {l > r ? (l + r) / 2f : TouchPanels.clamp(cx, l, r),
                t > b ? (t + b) / 2f : TouchPanels.clamp(cy, t, b)};
    }

    // Classic: moves each shown column (shownColumns), keeping their order,
    // to the rightmost columns' places in the layout file, each button to
    // the place in its own row there, so the arch stays and every punch
    // stays over its kick. Start, in the grid, goes with its button's column.
    private void closeGaps() {
        int[] places = shownColumns();
        for (int c = 0; c < GRID_COLUMNS.length; c++) {
            if (places[c] < 0 || places[c] == c) continue;
            for (int row = 0; row < 2; row++) {
                int b = GRID_COLUMNS[c][row];
                int id = b == startSlot ? R.id.btn_start : REMOTE_VIEWS[b];
                View v = findViewById(id);
                if (v == null || v.getVisibility() != View.VISIBLE) continue;
                float[] to = fileCentre(findViewById(REMOTE_VIEWS[GRID_COLUMNS[places[c]][row]]));
                float[] p = layoutPlace[editIndex(id)];
                if (p != null) {
                    p[0] = to[0];
                    p[1] = to[1];
                }
            }
        }
    }

    // An arcade panel: the d-pad where the stick is, each grid button in its
    // place on the panel (panelMap), Start in its hidden button's place or,
    // with Menu, in the top right corner.
    private void placePanel(int w, int h) {
        int pl = getPaddingLeft(), pt = getPaddingTop();
        int cw = w - pl - getPaddingRight(), ch = h - pt - getPaddingBottom();
        float density = getResources().getDisplayMetrics().density;
        float[][] places = TouchPanels.place(layout, cw, ch, density);
        for (float[] p : places) {
            p[0] += pl;
            p[1] += pt;
        }
        layoutPlace[0] = places[TouchPanels.PLACES];
        float[] startPlace = null;
        for (int b = 0; b < 8; b++) {
            int p = TouchPanels.placeOf(panelMap, b);
            if (p < 0) continue;
            layoutPlace[1 + b] = places[p].clone();
            if (b == startSlot) {
                startPlace = places[p].clone();
            }
        }
        float size = dpToPx(55), gap = dpToPx(10), margin = dpToPx(16);
        float x = w - getPaddingRight() - margin - size / 2f, y = pt + margin + size / 2f;
        if (startPlace != null) {
            layoutPlace[9] = startPlace;
        } else {
            layoutPlace[9] = new float[] {x, y, size};
            x -= size + gap;
        }
        layoutPlace[10] = new float[] {x, y, size};
    }

    private static int editIndex(int id) {
        for (int i = 0; i < EDIT_VIEWS.length; i++) {
            if (EDIT_VIEWS[i] == id) return i;
        }
        return -1;
    }

    /** The app's preferences, where the player's layouts are kept. */
    void setPrefs(SharedPreferences prefs) {
        this.prefs = prefs;
        reloadCustom();
    }

    /** Reads the player's changes to the current layout again. */
    void reloadCustom() {
        custom = TouchPanels.Custom.load(prefs, layout, EDIT_NAMES);
        requestLayout();
        applyLayout();
    }

    /** The game placed the attack buttons on the panels (TouchPanels.DEFAULT_MAP). */
    void setPanelMap(int map) {
        if (map == 0) {
            map = TouchPanels.DEFAULT_MAP;
        }
        if (map == panelMap) {
            return;
        }
        panelMap = map;
        requestLayout();
        applyLayout();
    }

    int layout() {
        return layout;
    }

    int panelMap() {
        return panelMap;
    }

    // The editor's access (TouchLayoutEditor).

    TouchPanels.Custom custom() {
        return custom;
    }

    void setCustom(TouchPanels.Custom c) {
        custom = c;
        applyLayout();
        invalidate();
    }

    void saveCustom() {
        if (prefs != null) {
            custom.save(prefs, layout, EDIT_NAMES);
        }
    }

    /** The element (an index in EDIT_VIEWS) drawn at x, y, or -1. */
    int elementAt(float x, float y) {
        int best = -1;
        float bestDist = Float.MAX_VALUE;
        for (int i = 0; i < EDIT_VIEWS.length; i++) {
            View v = findViewById(EDIT_VIEWS[i]);
            if (v == null || v.getVisibility() != View.VISIBLE) continue;
            RectF r = drawnRect(v);
            if (!r.contains(x, y)) continue;
            float d = (r.centerX() - x) * (r.centerX() - x) + (r.centerY() - y) * (r.centerY() - y);
            if (d < bestDist) {
                best = i;
                bestDist = d;
            }
        }
        return best;
    }

    /** Element i's {centre x, centre y, size} in the layout, before the player's changes. */
    float[] layoutPlace(int i) {
        return layoutPlace[i];
    }

    /** Where element i is drawn, or null while it is hidden. */
    RectF elementRect(int i) {
        View v = findViewById(EDIT_VIEWS[i]);
        if (v == null || v.getVisibility() != View.VISIBLE) return null;
        return drawnRect(v);
    }

    /**
     * Whether r, in this view's coordinates, overlaps a control drawn: the
     * d-pad, a button, Start, Menu or an analog stick. Nothing does while the
     * controls are hidden.
     */
    boolean overlapsControls(RectF r) {
        if (getVisibility() != View.VISIBLE) return false;
        for (int id : EDIT_VIEWS) {
            if (drawnOver(findViewById(id), r)) return true;
        }
        return drawnOver(findViewById(R.id.left_analog), r) || drawnOver(findViewById(R.id.right_analog), r);
    }

    // Whether v is drawn (it and the views it is in, up to this one, are
    // visible) and overlaps r.
    private boolean drawnOver(View v, RectF r) {
        if (v == null || v.getWidth() == 0 || v.getHeight() == 0) return false;
        for (View p = v; p != this; p = (View) p.getParent()) {
            if (p.getVisibility() != View.VISIBLE || !(p.getParent() instanceof View)) return false;
        }
        return RectF.intersects(drawnRect(v), r);
    }

    /**
     * While the player edits the layout, the buttons play nothing: every
     * button a finger or the remote holds is let go.
     */
    void setEditing(boolean on) {
        editing = on;
        releaseAll();
    }

    boolean isEditing() {
        return editing;
    }

    /** Lets go of every button, the d-pad and the sticks. */
    void releaseAll() {
        for (Integer id : new ArrayList<>(pointerStates.keySet())) {
            releasePointer(id);
        }
        leftJoyPointerId = -1;
        rightJoyPointerId = -1;
        if (isInitialized) {
            resetJoystick(findViewById(R.id.left_analog));
            resetJoystick(findViewById(R.id.right_analog));
            if (hatX != 0 || hatY != 0) {
                hatX = 0;
                hatY = 0;
                SDLControllerManager.onNativeHat(virtualDeviceId, 0, 0, 0);
            }
        }
        updateDpadVisual(0, 0);
    }

    /** The buttons shown that a TV remote can press, the arrows included. */
    List<View> navigationTargets() {
        List<View> targets = new ArrayList<>();
        if (getVisibility() != View.VISIBLE) {
            return targets;
        }
        for (int id : REMOTE_VIEWS) {
            addShown(targets, id);
        }
        for (int id : ARROW_VIEWS) {
            addShown(targets, id);
        }
        return targets;
    }

    private void addShown(List<View> targets, int id) {
        View v = findViewById(id);
        if (v != null && v.getVisibility() == View.VISIBLE) {
            targets.add(v);
        }
    }

    /** Whether v is one of the buttons a TV remote can press. */
    boolean isButton(View v) {
        int id = v.getId();
        for (int r : REMOTE_VIEWS) {
            if (r == id) return true;
        }
        for (int r : ARROW_VIEWS) {
            if (r == id) return true;
        }
        return false;
    }

    /** Registers the buttons' controller, if it isn't, as a touch does. */
    void ensureController() {
        if (!isInitialized) {
            initializeVirtualController();
        }
    }

    /**
     * Presses or releases a button for a TV remote, as a finger on it does:
     * its pad button or trigger, or for an arrow, the hat.
     */
    void pressTarget(View v, boolean down) {
        if (down) {
            ensureController();
        } else if (!isInitialized) {
            // The buttons were hidden meanwhile, and their controller went.
            v.setPressed(false);
            return;
        }
        int id = v.getId();
        for (int i = 0; i < REMOTE_VIEWS.length; i++) {
            if (REMOTE_VIEWS[i] == id) {
                handleInput(REMOTE_CODES[i], down);
                return;
            }
        }
        if (id == R.id.dp_up || id == R.id.dp_down) {
            hatY = down ? (id == R.id.dp_up ? -1 : 1) : 0;
        } else if (id == R.id.dp_left || id == R.id.dp_right) {
            hatX = down ? (id == R.id.dp_left ? -1 : 1) : 0;
        } else {
            return;
        }
        SDLControllerManager.onNativeHat(virtualDeviceId, 0, hatX, hatY);
        updateDpadVisual(hatX, hatY);
    }

    /**
     * Shows on each button the glyph image the game wrote for it in dir, or
     * its letter where it wrote none.
     */
    public void loadGlyphs(File dir) {
        for (int i = 0; i < GLYPH_NAMES.length; i++) {
            View v = findViewById(GLYPH_VIEWS[i]);
            if (!(v instanceof Button)) continue;
            Button button = (Button) v;
            if (!plainText.containsKey(GLYPH_VIEWS[i])) {
                plainText.put(GLYPH_VIEWS[i], button.getText());
                plainBackground.put(GLYPH_VIEWS[i], button.getBackground());
            }
            Drawable plain = plainBackground.get(GLYPH_VIEWS[i]);
            Bitmap glyph = BitmapFactory.decodeFile(new File(dir, GLYPH_NAMES[i] + ".png").getPath());
            if (glyph == null) {
                button.setText(plainText.get(GLYPH_VIEWS[i]));
                button.setBackground(plain);
            } else {
                button.setText("");
                Drawable image = new GlyphDrawable(glyph);
                button.setBackground(plain == null ? image : new LayerDrawable(new Drawable[] {plain, image}));
            }
        }
    }

    // A glyph fitted inside its bounds, a fifth of the way in, its pixels kept
    // sharp as the game draws them.
    static class GlyphDrawable extends Drawable {
        private final Bitmap bitmap;
        private final Paint paint = new Paint();
        private final Rect src;
        private final RectF dst = new RectF();

        GlyphDrawable(Bitmap bitmap) {
            this.bitmap = bitmap;
            src = new Rect(0, 0, bitmap.getWidth(), bitmap.getHeight());
            paint.setFilterBitmap(false);
        }

        @Override
        public void draw(Canvas canvas) {
            Rect b = getBounds();
            float inset = Math.min(b.width(), b.height()) * 0.2f;
            float scale = Math.min((b.width() - 2 * inset) / bitmap.getWidth(), (b.height() - 2 * inset) / bitmap.getHeight());
            float w = bitmap.getWidth() * scale / 2f, h = bitmap.getHeight() * scale / 2f;
            dst.set(b.exactCenterX() - w, b.exactCenterY() - h, b.exactCenterX() + w, b.exactCenterY() + h);
            canvas.drawBitmap(bitmap, src, dst, paint);
        }

        @Override
        public void setAlpha(int alpha) {
            paint.setAlpha(alpha);
            invalidateSelf();
        }

        @Override
        public void setColorFilter(ColorFilter colorFilter) {
            paint.setColorFilter(colorFilter);
            invalidateSelf();
        }

        @Override
        public int getOpacity() {
            return PixelFormat.TRANSLUCENT;
        }
    }
}
