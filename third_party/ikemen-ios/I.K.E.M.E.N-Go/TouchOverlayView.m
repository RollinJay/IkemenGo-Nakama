//
//  TouchOverlayView.m
//  I.K.E.M.E.N-Go
//
//  Created by Jesuszilla on 8/25/26.
//

#import "TouchOverlayView.h"
#import "AnalogJoystickView.h"
#import "GamepadInputs.h"
#import "SDLWindowFix.h"
#import <Foundation/Foundation.h>
#import <QuartzCore/QuartzCore.h>
#import <SDL2/SDL.h>

// The controller the buttons play as. The game recognises it by its name
// (touchControlsName in the engine's src/system_sdl.go); without a vendor and
// product ID, SDL keeps that name.
static const char * const TouchControlsName = "IKEMEN Touch Controls";

// The buttons the game can hide, button i being bit i of the set it sends
// (touchButtonTokens in src/touch_glyphs.go): a, b, c, x, y, z, d, w, Start
// and Menu, by their tags in TouchOverlayView.xib. The first eight are the
// attack grid.
static const NSInteger ButtonTags[] = {1, 2, 3, 4, 5, 6, 9, 10, 7, 8};
// The names of their glyph images.
static NSString * const GlyphNames[] = {@"a", @"b", @"c", @"x", @"y", @"z", @"d", @"w", @"start", @"menu"};
static const int ButtonCount = 10;
static const int GridButtons = 8;
static const int StartIndex = 8;
static const int MenuIndex = 9;
static const int AllButtons = (1 << 10) - 1;
static const int LayoutGrid = 1 << 14;
// The analog sticks show (On-screen Sticks: touchSticks in the engine's
// src/touch_glyphs.go), never on a panel; without it they are hidden and
// take no touches.
static const int TouchSticks = 1 << 15;
// The columns of the attack grid, right to left, each a punch over its kick,
// as indexes above: w over d, z over c (the heavies), y over b (the
// mediums), x over a (the lights). In the classic and grid layouts a column
// moves right over the gap only while both its buttons are hidden (and Start
// is not in its place); a column with one button shown keeps it in its row
// (ShownColumns), as Android's ControllerOverlay GRID_COLUMNS.
static const int GridColumns[4][2] = {{7, 6}, {5, 2}, {4, 1}, {3, 0}};

// Each of GridColumns' place, counting from the right, or -1 for a column
// hidden: one is shown while either of its buttons is in set, or Start takes
// one's place (slot). The shown ones keep their order in the rightmost
// places. As Android's ControllerOverlay shownColumns.
static void ShownColumns(int set, int slot, int places[4]) {
    int place = 0;
    for (int c = 0; c < 4; c++) {
        BOOL shown = NO;
        for (int row = 0; row < 2; row++) {
            int b = GridColumns[c][row];
            shown = shown || (set & (1 << b)) != 0 || b == slot;
        }
        places[c] = shown ? place++ : -1;
    }
}
// A button's look, as the Android app's round_button: a grey disc, darker
// while pressed, with a white rim 2 across at the Android buttons' size
// (ClassicButton), all at 0x88 (53%) opacity, faded by the player's opacity.
static const CGFloat ButtonFillGrey = 0x88 / 255.0;
static const CGFloat ButtonPressedGrey = 0x44 / 255.0;
static const CGFloat ButtonOpacity = 0x88 / 255.0;
static const CGFloat ButtonRim = 2.0;
// The classic and grid layouts as the Android app lays them out
// (third_party/ikemen-droid's virtual_controller.xml and ControllerOverlay's
// arrangeGrid), in points for its dp: the d-pad 50 from the left and 55 from
// the bottom; the attack grid, 320 by 220, 10 from the right and 55 from the
// bottom; the left analog stick beside the d-pad (34 on), level with its
// top; the right one 34 from the right at the very bottom (below); Menu and
// Start side by side, centred, 20 from the bottom, each with a margin of 5.
// Android measures these from the screen's edges (the game is immersive, so
// its overlay has no padding); here each is that far from its edge, or at
// the safe area's edge where that is further in (EdgeDistance).
static const CGFloat ClassicButton = 55;
static const CGFloat ClassicDPad = 150;
static const CGFloat ClassicDPadLeft = 50;
static const CGFloat ClassicBottom = 55;
static const CGFloat ClassicGridHeight = 220;
static const CGFloat ClassicGridRight = 10;
static const CGFloat ClassicStick = 125;
static const CGFloat ClassicStickGap = 34;
// The right stick: the layout file puts it below the grid with a top margin
// of -120, but RelativeLayout adds the grid's bottom margin (55) to that,
// which leaves its top 120 above the screen's bottom, and then fits it into
// those 120 (a stick 125 wide, 120 high, its base 80 across). It sits at the
// bottom right corner, not under the attack buttons, in every screenshot of
// the Android app. Here it is 120 square, centred where Android's is.
static const CGFloat ClassicRightStick = 120;
// Where Android draws that stick's base (80 across, centred in its view):
// its right edge 56.5 from the screen's right (34 + (125 - 80) / 2), its
// bottom 20 from the screen's bottom ((120 - 80) / 2).
static const CGFloat ClassicRightBaseRight = 56.5;
static const CGFloat ClassicRightBaseBottom = 20;
static const CGFloat ClassicMenuBottom = 20;
static const CGFloat ClassicMenuMargin = 5;
// Each grid button's centre in the classic layout, by button index (a, b, c,
// x, y, z, d, w), measured from the grid's top right corner, x to the left
// and y down: the columns 57 apart (55 and a margin of 2), the top row (w, z,
// y, x) 0, 0, 25 and 45 from the top, the bottom row (d, c, b, a) 67, 67, 87
// and 115.
static const CGFloat ClassicGrid[8][2] = {
    {198.5, 142.5}, // a
    {141.5, 114.5}, // b
    {84.5, 94.5},   // c
    {198.5, 72.5},  // x
    {141.5, 52.5},  // y
    {84.5, 27.5},   // z
    {27.5, 94.5},   // d
    {27.5, 27.5},   // w
};
// The grid layout: the buttons' gap and the rows' distance from the grid's
// top.
static const CGFloat GridGap = 6;
static const CGFloat GridTop = 20;
// How far in from a screen edge an element goes that the Android app puts
// distance from it: as far as on Android, but never into the safe area
// there (the Dynamic Island or the notch, the rounded corners, the home
// indicator). Adding the safe area to Android's distances instead put the
// classic layout's d-pad 112 points from an iPhone's left edge and 76 from
// its bottom, where Android has it 50 and 55 from the corner.
static CGFloat EdgeDistance(CGFloat distance, CGFloat inset) {
    return MAX(distance, inset);
}

// On a panel, Start and Menu at the top right: their size and spacing.
static const CGFloat CornerButtonSize = 55;
static const CGFloat CornerGap = 10;
static const CGFloat CornerMargin = 16;

// The views' own ways to let go (DPadView.m, AnalogJoystickView.m).
@interface DPadView (TouchOverlayRelease)
- (void)resetDPad;
@end
@interface AnalogJoystickView (TouchOverlayRelease)
- (void)resetHandle;
@end

@interface TouchOverlayView ()
@property (nonatomic, assign) GamepadButton activeButtons;
@property (nonatomic, strong) NSMutableSet<UIButton *> *currentlyPressedButtons;
@property (nonatomic, assign) CGSize lastKnownSize;
@property (nonatomic, assign, readwrite) BOOL controlsShown;
// The game's choice (setButtonsShown:): the buttons shown, the grid button
// whose place Start takes (-1 for none), and the grid layout.
@property (nonatomic, assign) int shownButtons;
@property (nonatomic, assign) int startSlot;
@property (nonatomic, assign) BOOL gridLayout;
// The analog sticks asked for (TouchSticks).
@property (nonatomic, assign) BOOL sticksShown;
@property (nonatomic, assign, readwrite) int layout;
@property (nonatomic, assign) uint32_t panelMap;
@property (nonatomic, strong) TouchCustomLayout *customLayout;
// Each button's glyph, over its background, and the title it has without one.
@property (nonatomic, strong) NSMutableDictionary<NSNumber *, UIImageView *> *glyphViews;
@property (nonatomic, strong) NSMutableDictionary<NSNumber *, NSString *> *plainTitles;
// The Select Game Folder button went for good (retireGameFolderButton).
@property (nonatomic, assign) BOOL gameFolderRetired;
@end

@implementation TouchOverlayView {
    // Each element's place in the layout (layoutPlace:centre:size:), in this
    // view's coordinates, before the player's changes.
    BOOL _placeKnown[TOUCH_EDIT_ELEMENTS];
    CGPoint _placeCentre[TOUCH_EDIT_ELEMENTS];
    CGFloat _placeSize[TOUCH_EDIT_ELEMENTS];
}

static int virtualJoystickIndex = -1;
static SDL_Joystick *virtualJoystick;
static SDL_JoystickID virtualJoystickID = -1;

- (void)setBounds:(CGRect)bounds {
    [super setBounds:bounds];
    NSLog(@"TouchOverlayView bounds changed to: %@", NSStringFromCGRect(bounds));
}

- (void)layoutSubviews {
    [super layoutSubviews];
    
    // Set ourselves as the control delegates (they should be created by here)
    _leftJoystickView.delegate = self;
    _rightJoystickView.delegate = self;
    _dPadView.delegate = self;
    
    self.vewlixButtonView.multipleTouchEnabled = YES;
    self.vewlixButtonView.userInteractionEnabled = YES;
    
    for (UIButton *btn in self.buttons) {
        btn.exclusiveTouch = NO;
        btn.userInteractionEnabled = NO;
        // A held button keeps its pressed look.
        [self styleButton:btn pressed:[self.currentlyPressedButtons containsObject:btn]];
    }
    
    // Reset timer and wake the overlay up when the device rotates
    if (!CGSizeEqualToSize(self.bounds.size, self.lastKnownSize)) {
        self.lastKnownSize = self.bounds.size;
        [self resetHideTimer];
    }

    [self applyVisibility];
    [self arrangeButtons];
    [self placeGameFolderButton];
}

- (instancetype)initWithCoder:(NSCoder *)coder {
    self = [super initWithCoder:coder];
    if (self) {
        [self commonInit];
    }
    return self;
}

- (void)awakeFromNib {
    [super awakeFromNib];
    
    if (self.leftJoystickView.delegate != nil || virtualJoystickIndex > -1) {
        return;
    }
    
    [self commonInit];
    [self setupViews];
    
    NSString *title = NSLocalizedString(@"gameFolderStr", @"Game folder selection button");
    [_gameFolderButton setTitle:title forState:UIControlStateNormal];
}

- (void)dealloc {
    [self detachVirtualJoystick];
}

- (instancetype)initWithFrame:(CGRect)frame {
    self = [super initWithFrame:frame];
    if (self) {
        [self commonInit];
        [self setupViews];
    }
    return self;
}

- (void)commonInit {
    _currentlyPressedButtons = [NSMutableSet set];
    // A touch reaches this far round itself, and a button as far round its
    // drawn edge: a finger up to 16 points off a button presses it, as the
    // Android app's 16 dp padding (ControllerOverlay getButtonsAt).
    _hitSlop = 8.0;
    _lastKnownSize = CGSizeZero;
    _controlsShown = YES;
    _shownButtons = AllButtons;
    _startSlot = -1;
    _gridLayout = NO;
    _sticksShown = NO;
    _layout = TouchLayoutClassic;
    _panelMap = TouchPanelDefaultMap;
    _customLayout = [TouchCustomLayout loadForLayout:_layout];
    _glyphViews = [NSMutableDictionary dictionary];
    _plainTitles = [NSMutableDictionary dictionary];
}

- (void)setupViews {
    if (virtualJoystickIndex > -1) {
        return;
    }
    
    self.multipleTouchEnabled = YES;
    self.userInteractionEnabled = YES;
    
    // Set the initial hide timer
    [self resetHideTimer];
}

- (void)resetHideTimer {
    // Cancel any previously scheduled hide perform request
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(hideOverlay) object:nil];
    self.alpha = 1.0;
    
    // Schedule hide overlay to run 5 seconds from now
    [self performSelector:@selector(hideOverlay) withObject:nil afterDelay:5.0];
}

- (void)hideOverlay {
    // The layout editor keeps them shown until the player closes it.
    if (self.editing) {
        return;
    }
#if TARGET_OS_SIMULATOR
    // Test hook, iOS Simulator builds only: test runs cannot touch the screen to
    // bring faded buttons back, and screenshot them at full opacity instead.
    if (getenv("IKEMEN_TEST_KEEP_TOUCH_CONTROLS") != NULL) {
        return;
    }
#endif
    // Fade out smoothly
    [UIView animateWithDuration:0.3 animations:^{
        self.alpha = 0.025f;
    } completion:nil];
}


#pragma mark - Game Folder button
- (IBAction)gameFolderButtonTapped:(id)sender {
    [self.delegate touchOverlayDidTapGameFolder:self];
}

- (void)placeGameFolderButton {
    UIButton *folder = self.gameFolderButton;
    if (!folder || !folder.superview) {
        return;
    }
    if (self.gameFolderRetired) {
        folder.hidden = YES;
        return;
    }
    if (CGRectIsEmpty(folder.bounds)) {
        return;
    }
    CGRect r = CGRectInset([self convertRect:folder.bounds fromView:folder], -4, -4);
    BOOL covers = [self rectOverlapsControls:r];
    for (UIView *v in self.gameFolderKeepClear) {
        if (!covers && v != folder && [self isShown:v] && v.superview
            && CGRectIntersectsRect(r, [self convertRect:v.bounds fromView:v])) {
            covers = YES;
        }
    }
    folder.hidden = covers;
}

- (void)retireGameFolderButton {
    self.gameFolderRetired = YES;
    self.gameFolderButton.hidden = YES;
}

#pragma mark - Multi-touch Behavior
- (UIView *)hitTest:(CGPoint)point withEvent:(UIEvent *)event {
    if (!self.userInteractionEnabled) {
        return nil;
    }

    if ([self pointInside:point withEvent:event]) {
        if (self.alpha < 1.0) {
            [self resetHideTimer];
        }

        UIView *hitView = [super hitTest:point withEvent:event];

        // The right stick before the buttons, as on Android (ControllerOverlay
        // onTouchEvent), wherever the layout moved it: outside
        // vewlixButtonView, which holds it, that view's hit test would not
        // reach it. Not over the layout editor or the app's own buttons.
        AnalogJoystickView *stick = self.rightJoystickView;
        if (!self.editing && stick && [self isShown:stick]
            && CGRectContainsPoint([self convertRect:stick.bounds fromView:stick], point)
            && (hitView == nil || hitView == self || hitView == self.superview || hitView == self.vewlixButtonView
                || hitView == self.contentView || [hitView isDescendantOfView:stick])) {
            return stick;
        }

        if (hitView && hitView != self && hitView != self.superview && hitView != self.vewlixButtonView && hitView != self.contentView) {
            return hitView;
        }
        
        // god this is hacky
        if (hitView == self.vewlixButtonView) {
            CGPoint pointInVewlix = [self convertPoint:point toView:self.vewlixButtonView];
            UIView *deeperHit = [self.vewlixButtonView hitTest:pointInVewlix withEvent:event];
            if (deeperHit && deeperHit != self.vewlixButtonView) {
                return deeperHit;
            }
        }
        return self;
    }
    
    return nil;
}

- (void)touchesBegan:(NSSet<UITouch *> *)touches withEvent:(nullable UIEvent *)event {
    [super touchesBegan:touches withEvent:event];
    [self processTouches:event.allTouches];
    [self resetHideTimer];
}

- (void)touchesMoved:(NSSet<UITouch *> *)touches withEvent:(nullable UIEvent *)event {
    [super touchesMoved:touches withEvent:event];
    [self processTouches:event.allTouches];
    [self resetHideTimer];
}

- (void)touchesEnded:(NSSet<UITouch *> *)touches withEvent:(nullable UIEvent *)event {
    [super touchesEnded:touches withEvent:event];
    [self processTouches:event.allTouches];
    [self resetHideTimer];
}

- (void)touchesCancelled:(NSSet<UITouch *> *)touches withEvent:(nullable UIEvent *)event {
    [super touchesCancelled:touches withEvent:event];
    [self processTouches:event.allTouches];
    [self resetHideTimer];
}

// This method processes touch events so that multiple button presses (A+B, X+Y, X+A, etc.) work
- (void)processTouches:(NSSet<UITouch *> *)touches {
    NSMutableSet<UIButton *> *newPressedButtons = [NSMutableSet set];
    
    // Evaluate active touch locations across the view. Hidden buttons take
    // none, and none do while the controls are hidden.
    for (UITouch *touch in touches) {
        if (!self.controlsShown || self.editing) {
            break;
        }
        // A finger on a stick plays the stick alone, as on Android, even
        // where a button reaches under it.
        if ([touch.view isDescendantOfView:self.leftJoystickView] || [touch.view isDescendantOfView:self.rightJoystickView]) {
            continue;
        }
        if (touch.phase == UITouchPhaseBegan || touch.phase == UITouchPhaseMoved || touch.phase == UITouchPhaseStationary) {
            CGPoint loc = [touch locationInView:self];
            CGRect touchRect = CGRectMake(loc.x - _hitSlop, loc.y - _hitSlop, _hitSlop * 2.0, _hitSlop * 2.0);
            
            for (UIButton *button in self.buttons) {
                if (button.hidden) {
                    continue;
                }
                CGRect buttonFrameInSelf = [self convertRect:button.bounds fromView:button];
                CGRect expandedFrame = CGRectInset(buttonFrameInSelf, -self.hitSlop, -self.hitSlop);
                if (CGRectIntersectsRect(expandedFrame, touchRect)) {
                    [newPressedButtons addObject:button];
                }
            }
        }
    }
    
    // Evaluate transitions for EVERY button explicitly
    for (UIButton *btn in self.buttons) {
        BOOL wasPressed = [self.currentlyPressedButtons containsObject:btn];
        BOOL isPressed = [newPressedButtons containsObject:btn];

        if (isPressed && !wasPressed) {
            // Finger slid onto or tapped the button
            [self handleButtonState:btn isPressed:YES];
            [self.currentlyPressedButtons addObject:btn];
            
        } else if (!isPressed && wasPressed) {
            // Finger slid off the button or lifted
            [self handleButtonState:btn isPressed:NO];
            [self.currentlyPressedButtons removeObject:btn];
        }
        
        [self styleButton:btn pressed:isPressed];
    }
}

// A button's look, pressed or not (the Android app's round_button), faded as
// the player chose. The rim and the round corners scale with the button.
- (void)styleButton:(UIButton *)btn pressed:(BOOL)pressed {
    CGFloat width = btn.bounds.size.width;
    btn.alpha = self.customLayout.alpha;
    btn.backgroundColor = [UIColor colorWithWhite:(pressed ? ButtonPressedGrey : ButtonFillGrey) alpha:ButtonOpacity];
    btn.layer.borderColor = [UIColor colorWithWhite:1.0 alpha:ButtonOpacity].CGColor;
    // A letter, where there is no glyph, in black as Android's buttons write
    // it (the app's Theme.NoTitleBar.Fullscreen).
    [btn setTitleColor:[UIColor blackColor] forState:UIControlStateNormal];
    btn.layer.borderWidth = width > 0 ? ButtonRim * width / ClassicButton : ButtonRim;
    if (width > 0) {
        btn.layer.cornerRadius = width / 2.0;
    }
}

- (void)initVirtualJoystick {
    if (virtualJoystickIndex < 0 && _sdlWasInit && self.controlsShown) {
        if (SDL_WasInit(SDL_INIT_JOYSTICK) == 0) {
            SDL_InitSubSystem(SDL_INIT_JOYSTICK);
        }
        
        // Force SDL event pump to ensure virtual device subsystem registers
        SDL_PumpEvents();

        // As SDL_JoystickAttachVirtual(SDL_JOYSTICK_TYPE_GAMECONTROLLER, 6, 15, 1),
        // with the name the game knows the touch controls by.
        SDL_VirtualJoystickDesc desc;
        SDL_zero(desc);
        desc.version = SDL_VIRTUAL_JOYSTICK_DESC_VERSION;
        desc.type = SDL_JOYSTICK_TYPE_GAMECONTROLLER;
        desc.naxes = 6;
        desc.nbuttons = 15;
        desc.nhats = 1;
        desc.name = TouchControlsName;
        virtualJoystickIndex = SDL_JoystickAttachVirtualEx(&desc);

        if (virtualJoystickIndex >= 0) {
            virtualJoystickID = SDL_JoystickGetDeviceInstanceID(virtualJoystickIndex);
            SDL_PumpEvents();
            virtualJoystick = SDL_JoystickOpen(virtualJoystickIndex);
        }
    }
}

// Removes the buttons' controller, if there is one: the game closes it, and a
// real controller moves into its slot (packControllers in src/system_sdl.go).
- (void)detachVirtualJoystick {
    if (virtualJoystickIndex < 0) {
        return;
    }
    if (SDL_WasInit(SDL_INIT_JOYSTICK) == 0) {
        // SDL quit, and took the joystick with it.
        virtualJoystick = NULL;
        virtualJoystickIndex = -1;
        virtualJoystickID = -1;
        return;
    }
    if (virtualJoystick != NULL) {
        SDL_JoystickClose(virtualJoystick);
        virtualJoystick = NULL;
    }
    // Its device index may have changed since it was attached.
    for (int i = 0; i < SDL_NumJoysticks(); i++) {
        if (SDL_JoystickGetDeviceInstanceID(i) == virtualJoystickID) {
            SDL_JoystickDetachVirtual(i);
            break;
        }
    }
    virtualJoystickIndex = -1;
    virtualJoystickID = -1;
}

#pragma mark - AnalogJoystickDelegate
- (void)joystick:(AnalogJoystickView *)joystick didMoveX:(CGFloat)x y:(CGFloat)y {
    if (self.editing || ![self isShown:joystick]) {
        // Held from before the editor opened, or from before the stick
        // hid: centred.
        x = 0;
        y = 0;
    }
    [self initVirtualJoystick];
    [self resetHideTimer];
    if (virtualJoystick == NULL) {
        return;
    }
    SInt16 sX = 0;
    SInt16 sY = 0;
    // Convert [-1.0,1.0] to [-32768,32767]
    if (x < 0) {
        sX = (SInt16)SDL_clamp((SInt16)(x * 32768.0), -32768, 32767);
    } else {
        sX = (SInt16)SDL_clamp((SInt16)(x * 32767.0), -32768, 32767);
    }
    if (y < 0) {
        sY = (SInt16)SDL_clamp((SInt16)(y * -32767.0), -32768, 32767);
    } else {
        sY = (SInt16)SDL_clamp((SInt16)(y * -32768.0), -32768, 32767);
    }
    // Handle stick movement
    SDL_JoystickSetVirtualAxis(virtualJoystick, (int)joystick.tag, sX);
    SDL_JoystickSetVirtualAxis(virtualJoystick, (int)(joystick.tag+1), sY);
}

#pragma mark - Buttons
- (IBAction)buttonTouchDown:(UIButton *)sender {
    [self handleButtonState:sender isPressed:YES];
}

- (IBAction)buttonTouchUp:(UIButton *)sender {
    [self handleButtonState:sender isPressed:NO];
}

- (void)handleButtonState:(UIButton * )sender isPressed:(BOOL)isPressed {
    [self initVirtualJoystick];
    [self resetHideTimer];
    if (virtualJoystick == NULL) {
        return;
    }
    GamepadButton buttonIndex = (1 << sender.tag);
    SDL_GameControllerButton sdlButton = SDL_CONTROLLER_BUTTON_INVALID;
    SDL_GameControllerAxis sdlAxis = SDL_CONTROLLER_AXIS_INVALID;
    
    switch (buttonIndex) {
        case GamepadButtonA:
            sdlButton = SDL_CONTROLLER_BUTTON_A;
            break;
        case GamepadButtonB:
            sdlButton = SDL_CONTROLLER_BUTTON_B;
            break;
        case GamepadButtonC:
            sdlAxis = SDL_CONTROLLER_AXIS_TRIGGERRIGHT;
            break;
        case GamepadButtonX:
            sdlButton = SDL_CONTROLLER_BUTTON_X;
            break;
        case GamepadButtonY:
            sdlButton = SDL_CONTROLLER_BUTTON_Y;
            break;
        case GamepadButtonZ:
            sdlButton = SDL_CONTROLLER_BUTTON_RIGHTSHOULDER;
            break;
        case GamepadButtonS:
            sdlButton = SDL_CONTROLLER_BUTTON_START;
            break;
        case GamepadButtonM:
            sdlButton = SDL_CONTROLLER_BUTTON_BACK;
            break;
        case GamepadButtonD:
            sdlButton = SDL_CONTROLLER_BUTTON_LEFTSHOULDER;
            break;
        case GamepadButtonW:
            sdlAxis = SDL_CONTROLLER_AXIS_TRIGGERLEFT;
            break;
        case GamepadButtonNone:
        default:
            sdlButton = SDL_CONTROLLER_BUTTON_INVALID;
            sdlAxis = SDL_CONTROLLER_AXIS_INVALID;
            break;
    }
    
    if (sdlButton >= 0) {
        SDL_JoystickSetVirtualButton(virtualJoystick, (int)sdlButton, isPressed ? SDL_PRESSED : SDL_RELEASED);
        SDL_JoystickUpdate();
    }
    if (sdlAxis >= 0) {
        SDL_JoystickSetVirtualAxis(virtualJoystick, sdlAxis, isPressed ? 32767 : 0);
        SDL_JoystickUpdate();
    }
}

#pragma mark - Shown buttons, layout and glyphs

- (UIButton *)buttonAtIndex:(int)i {
    for (UIButton *btn in self.buttons) {
        if (btn.tag == ButtonTags[i]) {
            return btn;
        }
    }
    return nil;
}

// Lets go of every button a finger holds.
- (void)releaseAllButtons {
    for (UIButton *btn in [self.currentlyPressedButtons allObjects]) {
        [self handleButtonState:btn isPressed:NO];
        [self styleButton:btn pressed:NO];
    }
    [self.currentlyPressedButtons removeAllObjects];
}

- (void)setControlsShown:(BOOL)shown {
    if (shown == _controlsShown) {
        return;
    }
    _controlsShown = shown;
    if (!shown) {
        [self releaseAllButtons];
        [self detachVirtualJoystick];
    }
    [self applyVisibility];
    [self setNeedsLayout];
}

- (void)setButtonsShown:(int)message {
    int slot = ((message >> 10) & 0xF) - 1;
    // The layout, or from a game that sends none, the grid bit.
    int layout = (int)(((uint32_t)message >> 16) & 0xF);
    if (layout == 0) {
        layout = (message & LayoutGrid) != 0 ? TouchLayoutGrid : TouchLayoutClassic;
    } else if (layout > TouchLayoutStaggered) {
        layout = TouchLayoutClassic;
    }
    BOOL grid = layout == TouchLayoutGrid;
    BOOL sticks = (message & TouchSticks) != 0;
    int set = message & AllButtons;
    // Start goes into the grid only over a hidden grid button, and only if it
    // shows itself.
    if (slot >= GridButtons || (slot >= 0 && (set & (1 << slot)) != 0) || (set & (1 << StartIndex)) == 0) {
        slot = -1;
    }
    if (set == _shownButtons && slot == _startSlot && layout == _layout && sticks == _sticksShown) {
        return;
    }
    _shownButtons = set;
    _startSlot = slot;
    _gridLayout = grid;
    _sticksShown = sticks;
    if (layout != _layout) {
        _layout = layout;
        // Each layout keeps the player's own changes, its opacity too.
        self.customLayout = [TouchCustomLayout loadForLayout:layout];
        for (UIButton *btn in self.buttons) {
            [self styleButton:btn pressed:[self.currentlyPressedButtons containsObject:btn]];
        }
    }
    for (int i = 0; i < ButtonCount; i++) {
        UIButton *btn = [self buttonAtIndex:i];
        if (btn && (set & (1 << i)) == 0 && [self.currentlyPressedButtons containsObject:btn]) {
            [self handleButtonState:btn isPressed:NO];
            [self.currentlyPressedButtons removeObject:btn];
            [self styleButton:btn pressed:NO];
        }
    }
    [self applyVisibility];
    [self arrangeButtons];
    [self setNeedsLayout];
}

// Shows or hides each part, for controlsShown and the buttons the game chose.
- (void)applyVisibility {
    BOOL shown = self.controlsShown;
    // The analog sticks only when the game asks for them (TouchSticks), and
    // never on a panel, where its buttons go. Hidden, one a finger holds
    // lets go (and joystick:didMoveX:y: keeps it centred).
    BOOL sticks = self.sticksShown && !TouchLayoutIsPanel(self.layout);
    BOOL sticksWere = [self isShown:self.leftJoystickView] || [self isShown:self.rightJoystickView];
    self.dPadView.hidden = !shown;
    self.leftJoystickView.hidden = !shown || !sticks;
    self.rightJoystickView.hidden = !sticks;
    if (sticksWere && !sticks && virtualJoystick != NULL) {
        [self.leftJoystickView resetHandle];
        [self.rightJoystickView resetHandle];
    }
    self.vewlixButtonView.hidden = !shown;
    // The player's opacity, on what the editor moves as on Android: the
    // d-pad and the buttons (with their pressed look), not the sticks.
    self.dPadView.alpha = self.customLayout.alpha;
    for (int i = 0; i < ButtonCount; i++) {
        [self buttonAtIndex:i].hidden = !shown || (self.shownButtons & (1 << i)) == 0;
    }
}

// Element i of TouchEditNames: the d-pad, then buttons 0 to 9.
- (UIView *)elementView:(int)i {
    if (i == 0) {
        return self.dPadView;
    }
    return i < TOUCH_EDIT_ELEMENTS ? [self buttonAtIndex:i - 1] : nil;
}

// v's centre in this view's coordinates as the xib places it, without its
// transform.
- (CGPoint)naturalCentre:(UIView *)v {
    return [v.superview convertPoint:v.center toView:self];
}

- (void)setPlace:(int)i centre:(CGPoint)centre size:(CGFloat)size {
    _placeKnown[i] = YES;
    _placeCentre[i] = centre;
    _placeSize[i] = size;
}

// Lays everything out, as the Android app does (third_party/ikemen-droid's
// ControllerOverlay applyLayout): first where the layout puts each element
// (arrangeGrid or placePanel), then where the player moved and resized it
// (customLayout), by a transform from its place in the xib (Auto Layout and
// the xib's frames stay as they are).
- (void)arrangeButtons {
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS; i++) {
        [self elementView:i].transform = CGAffineTransformIdentity;
        _placeKnown[i] = NO;
    }
    // The sticks too, which only the classic and grid layouts place.
    self.leftJoystickView.transform = CGAffineTransformIdentity;
    self.rightJoystickView.transform = CGAffineTransformIdentity;
    for (int i = 0; i < GridButtons; i++) {
        if (![self buttonAtIndex:i]) {
            return; // not loaded yet
        }
    }
    // The buttons' own places first: Auto Layout reaches the xib's views
    // after this one's layoutSubviews.
    [self.vewlixButtonView.superview layoutIfNeeded];
    if (self.bounds.size.width <= 0 || self.bounds.size.height <= 0) {
        return;
    }
    if (TouchLayoutIsPanel(self.layout)) {
        [self placePanel];
    } else {
        [self arrangeGrid];
    }
    // The places the layout gave by moving the views, and those it left.
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS; i++) {
        UIView *v = [self elementView:i];
        if (!v || _placeKnown[i]) {
            continue;
        }
        CGPoint c = [self naturalCentre:v];
        [self setPlace:i centre:CGPointMake(c.x + v.transform.tx, c.y + v.transform.ty) size:v.bounds.size.width];
    }
    [self applyCustom];
#if TARGET_OS_SIMULATOR
    [self logPlaces];
#endif
}

#if TARGET_OS_SIMULATOR
// Test hook, iOS Simulator builds only: logs where each element is drawn
// (centre and width, in points, "-" for hidden), whenever that changes, as
// "[TouchLayout] ..." for build/ios-simulator-test, which checks the
// classic and grid layouts' numbers against the Android app's.
- (void)logPlaces {
    static NSString *last;
    UIEdgeInsets in = self.safeAreaInsets;
    // The game's choice too: the buttons shown (hex, bit i for button i),
    // Start's grid button (-1 for none) and the sticks asked for.
    NSMutableString *line = [NSMutableString stringWithFormat:@"[TouchLayout] layout=%@ screen=%.0fx%.0f safe=%.0f,%.0f,%.0f,%.0f set=%x slot=%d sticks=%d",
                             TouchLayoutName(self.layout), self.bounds.size.width, self.bounds.size.height,
                             in.top, in.left, in.bottom, in.right, self.shownButtons, self.startSlot, self.sticksShown ? 1 : 0];
    static NSString * const names[] = {@"dpad", @"a", @"b", @"c", @"x", @"y", @"z", @"d", @"w", @"start", @"menu", @"lstick", @"rstick"};
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS + 2; i++) {
        UIView *v = i < TOUCH_EDIT_ELEMENTS ? [self elementView:i]
                  : (i == TOUCH_EDIT_ELEMENTS ? self.leftJoystickView : self.rightJoystickView);
        if (![self isShown:v]) {
            [line appendFormat:@" %@=-", names[i]];
            continue;
        }
        CGRect r = [self convertRect:v.bounds fromView:v];
        [line appendFormat:@" %@=%.1f,%.1f,%.1f", names[i], CGRectGetMidX(r), CGRectGetMidY(r), r.size.width];
    }
    if (![line isEqualToString:last]) {
        last = [line copy];
        NSLog(@"%@", line);
    }
}
#endif

// Moves and scales each element to its place, or the player's.
- (void)applyCustom {
    CGSize size = self.bounds.size;
    TouchCustomLayout *custom = self.customLayout;
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS; i++) {
        UIView *v = [self elementView:i];
        if (!v || !_placeKnown[i]) {
            continue;
        }
        CGPoint c = _placeCentre[i];
        CGFloat diameter = _placeSize[i];
        CGFloat width = v.bounds.size.width;
        CGFloat scale = width > 0 ? diameter / width : 1.0;
        if ([custom hasPosition:i]) {
            CGPoint own = [custom centreOf:i];
            diameter *= [custom sizeOf:i];
            scale = width > 0 ? diameter / width : 1.0;
            // Wherever the player put it, or a saved place puts it on this
            // screen, it stays whole inside the safe area.
            c = [self clampCentre:CGPointMake(own.x * size.width, own.y * size.height)
                       halfWidth:width * scale / 2.0
                      halfHeight:v.bounds.size.height * scale / 2.0];
        }
        CGPoint natural = [self naturalCentre:v];
        v.transform = CGAffineTransformScale(CGAffineTransformMakeTranslation(c.x - natural.x, c.y - natural.y), scale, scale);
    }
}

// c moved as little as it takes for a rectangle reaching hw and hh from it
// to stay inside the safe area; centred in it where that is too small. As
// the Android app's ControllerOverlay clampCentre.
- (CGPoint)clampCentre:(CGPoint)c halfWidth:(CGFloat)hw halfHeight:(CGFloat)hh {
    CGRect area = UIEdgeInsetsInsetRect(self.bounds, self.safeAreaInsets);
    CGFloat l = CGRectGetMinX(area) + hw, r = CGRectGetMaxX(area) - hw;
    CGFloat t = CGRectGetMinY(area) + hh, b = CGRectGetMaxY(area) - hh;
    return CGPointMake(l > r ? (l + r) / 2.0 : MIN(MAX(c.x, l), r),
                       t > b ? (t + b) / 2.0 : MIN(MAX(c.y, t), b));
}

// An arcade panel (TouchPanelPlace): the d-pad where the stick is, each
// attack button in its place on the panel (panelMap), Start in its hidden
// button's place or, with Menu, in the top right corner.
- (void)placePanel {
    // TouchPanelPlace keeps a margin (TOUCH_PANEL_MARGIN, 16) inside the
    // area it gets, as Android does inside the screen: the area reaches past
    // the safe area by up to that much, so that the panel's edges are 16
    // from the screen's as on Android, or at the safe area's (EdgeDistance).
    UIEdgeInsets in = self.safeAreaInsets;
    CGFloat m = TOUCH_PANEL_MARGIN;
    UIEdgeInsets reach = UIEdgeInsetsMake(EdgeDistance(m, in.top) - m, EdgeDistance(m, in.left) - m,
                                          EdgeDistance(m, in.bottom) - m, EdgeDistance(m, in.right) - m);
    CGRect area = UIEdgeInsetsInsetRect(self.bounds, reach);
    TouchPanelPlacement placement = TouchPanelPlace(self.layout, area);
    [self setPlace:0 centre:placement.dpadCentre size:placement.dpad];
    BOOL startPlaced = NO;
    for (int b = 0; b < GridButtons; b++) {
        int p = TouchPanelPlaceOf(self.panelMap, b);
        if (p < 0) {
            continue;
        }
        [self setPlace:1 + b centre:placement.centre[p] size:placement.button];
        if (b == self.startSlot) {
            [self setPlace:1 + StartIndex centre:placement.centre[p] size:placement.button];
            startPlaced = YES;
        }
    }
    // The Select Game Folder button keeps clear of them
    // (placeGameFolderButton), as on Android.
    CGFloat x = CGRectGetMaxX(area) - CornerMargin - CornerButtonSize / 2.0;
    CGFloat y = CGRectGetMinY(area) + CornerMargin + CornerButtonSize / 2.0;
    if (!startPlaced) {
        [self setPlace:1 + StartIndex centre:CGPointMake(x, y) size:CornerButtonSize];
        x -= CornerButtonSize + CornerGap;
    }
    [self setPlace:1 + MenuIndex centre:CGPointMake(x, y) size:CornerButtonSize];
}

// The classic and grid layouts, placed as the Android app places them
// (ClassicGrid and the other Classic sizes above): in both the attack
// buttons stand in columns (GridColumns), the shown columns keeping their
// order in the rightmost columns' places (ShownColumns), each button in its
// own row, Start in the place of the grid button start.slot names. The
// classic layout takes the xib's arched places (ControllerOverlay
// closeGaps), the grid layout two straight rows (ControllerOverlay
// arrangeGrid). Menu and Start sit side by side at the bottom, Menu on the
// left; one alone is centred. The analog sticks go where Android's are.
- (void)arrangeGrid {
    UIView *start = [self buttonAtIndex:StartIndex];
    UIView *menu = [self buttonAtIndex:MenuIndex];
    int slot = start ? self.startSlot : -1;
    CGRect area = UIEdgeInsetsInsetRect(self.bounds, self.safeAreaInsets);
    UIEdgeInsets in = self.safeAreaInsets;
    CGRect screen = self.bounds;
    // The attack grid's top right corner, and the bottom of the d-pad and
    // the grid, each as far from the screen's edges as on Android
    // (EdgeDistance).
    CGFloat right = CGRectGetMaxX(screen) - EdgeDistance(ClassicGridRight, in.right);
    CGFloat bottom = CGRectGetMaxY(screen) - EdgeDistance(ClassicBottom, in.bottom);
    CGFloat top = bottom - ClassicGridHeight;
    CGFloat dpadLeft = CGRectGetMinX(screen) + EdgeDistance(ClassicDPadLeft, in.left);
    [self setPlace:0 centre:CGPointMake(dpadLeft + ClassicDPad / 2.0, bottom - ClassicDPad / 2.0) size:ClassicDPad];
    // Every grid button's own classic place first; the layouts move them.
    for (int i = 0; i < GridButtons; i++) {
        [self setPlace:1 + i centre:CGPointMake(right - ClassicGrid[i][0], top + ClassicGrid[i][1]) size:ClassicButton];
    }

    int places[4];
    ShownColumns(self.shownButtons, slot, places);
    if (self.gridLayout) {
        // Each column's distance from the grid's right edge, as Android's
        // right margins: the shown columns from the right, the hidden ones
        // after them, out of the way.
        CGFloat topY = top + GridTop + ClassicButton / 2.0;
        CGFloat bottomY = topY + ClassicButton + GridGap;
        int next = 0; // the first place after the shown columns
        for (int c = 0; c < 4; c++) {
            if (places[c] >= 0) {
                next++;
            }
        }
        for (int c = 0; c < 4; c++) {
            int place = places[c] >= 0 ? places[c] : next++;
            CGFloat x = right - place * (ClassicButton + GridGap) - ClassicButton / 2.0;
            for (int row = 0; row < 2; row++) {
                int b = GridColumns[c][row];
                CGPoint centre = CGPointMake(x, row == 0 ? topY : bottomY);
                [self setPlace:1 + b centre:centre size:ClassicButton];
                if (b == slot) {
                    [self setPlace:1 + StartIndex centre:centre size:ClassicButton];
                }
            }
        }
    } else {
        // Classic: each shown column to its place's column in the xib, each
        // button (and Start, in its button's place) to that column's place
        // in its own row, so the arch stays and every punch stays over its
        // kick.
        for (int c = 0; c < 4; c++) {
            if (places[c] < 0) {
                continue;
            }
            for (int row = 0; row < 2; row++) {
                int b = GridColumns[c][row];
                int e = b == slot ? StartIndex : b;
                if (e != StartIndex && (self.shownButtons & (1 << b)) == 0) {
                    continue;
                }
                int spot = GridColumns[places[c]][row];
                [self setPlace:1 + e centre:CGPointMake(right - ClassicGrid[spot][0], top + ClassicGrid[spot][1]) size:ClassicButton];
            }
        }
    }

    // Menu and Start, centred together at the bottom; one alone in the
    // middle.
    BOOL startHere = start && !start.hidden && slot < 0;
    BOOL menuHere = menu && !menu.hidden;
    CGFloat half = startHere && menuHere ? ClassicButton / 2.0 + ClassicMenuMargin : 0;
    CGFloat cy = CGRectGetMaxY(screen) - EdgeDistance(ClassicMenuBottom + ClassicMenuMargin, in.bottom) - ClassicButton / 2.0;
    [self setPlace:1 + MenuIndex centre:CGPointMake(CGRectGetMidX(area) - half, cy) size:ClassicButton];
    if (slot < 0) {
        [self setPlace:1 + StartIndex centre:CGPointMake(CGRectGetMidX(area) + half, cy) size:ClassicButton];
    }

    // The sticks: the left one beside the d-pad, level with its top; the
    // right one in the bottom right corner (ClassicRightStick). Each takes
    // touches across its whole view but draws only its middle two thirds
    // (AnalogJoystickView), as on Android. The right one's drawn base is
    // where Android draws it, or at the safe area's edge
    // (ClassicRightBaseRight/Bottom, EdgeDistance); its view reaches past
    // that by a sixth, toward the screen's edges, as Android's does. Keeping
    // the whole view inside the safe area instead lifted it into the attack
    // buttons' reach on an iPad (its top 20 higher than Android's, over the
    // bottom of MK) and put its base 28 further in than Android's on an
    // iPhone.
    [self placeView:self.leftJoystickView
             centre:CGPointMake(dpadLeft + ClassicDPad + ClassicStickGap + ClassicStick / 2.0,
                                bottom - ClassicDPad + ClassicStick / 2.0)
               size:ClassicStick];
    CGFloat baseRadius = ClassicRightStick / 3.0;
    [self placeView:self.rightJoystickView
             centre:CGPointMake(CGRectGetMaxX(screen) - EdgeDistance(ClassicRightBaseRight, in.right) - baseRadius,
                                CGRectGetMaxY(screen) - EdgeDistance(ClassicRightBaseBottom, in.bottom) - baseRadius)
               size:ClassicRightStick];
}

// Moves and scales v, by a transform from its place in the xib, so that it
// is drawn size across with its centre at c, in this view's coordinates.
- (void)placeView:(UIView *)v centre:(CGPoint)c size:(CGFloat)size {
    CGFloat width = v.bounds.size.width;
    if (!v || width <= 0) {
        return;
    }
    CGPoint natural = [self naturalCentre:v];
    CGFloat scale = size / width;
    v.transform = CGAffineTransformScale(CGAffineTransformMakeTranslation(c.x - natural.x, c.y - natural.y), scale, scale);
}

- (void)loadGlyphsFromDirectory:(NSString *)dir {
    for (int i = 0; i < ButtonCount; i++) {
        UIButton *btn = [self buttonAtIndex:i];
        if (!btn) {
            continue;
        }
        NSNumber *key = @(i);
        if (!self.plainTitles[key]) {
            self.plainTitles[key] = [btn titleForState:UIControlStateNormal] ?: @"";
        }
        UIImageView *glyph = self.glyphViews[key];
        if (!glyph) {
            // A fifth of the way in, its pixels kept sharp as the game draws them.
            CGFloat inset = MIN(btn.bounds.size.width, btn.bounds.size.height) * 0.2;
            glyph = [[UIImageView alloc] initWithFrame:CGRectInset(btn.bounds, inset, inset)];
            glyph.autoresizingMask = UIViewAutoresizingFlexibleWidth | UIViewAutoresizingFlexibleHeight;
            glyph.contentMode = UIViewContentModeScaleAspectFit;
            glyph.userInteractionEnabled = NO;
            glyph.layer.magnificationFilter = kCAFilterNearest;
            glyph.layer.minificationFilter = kCAFilterNearest;
            [btn addSubview:glyph];
            self.glyphViews[key] = glyph;
        }
        UIImage *image = [self glyphNamed:GlyphNames[i] inDirectory:dir];
        glyph.image = image;
        glyph.hidden = image == nil;
        [btn setTitle:image ? @"" : self.plainTitles[key] forState:UIControlStateNormal];
    }
    // The d-pad's direction glyphs, where the Android app's arrows show them.
    [self.dPadView setGlyphUp:[self glyphNamed:@"up" inDirectory:dir]
                         down:[self glyphNamed:@"down" inDirectory:dir]
                         left:[self glyphNamed:@"left" inDirectory:dir]
                        right:[self glyphNamed:@"right" inDirectory:dir]];
}

// The glyph image the game wrote as dir/<name>.png, or nil. Read afresh: the
// game rewrites the files under the same names.
- (UIImage *)glyphNamed:(NSString *)name inDirectory:(NSString *)dir {
    NSString *path = [dir stringByAppendingPathComponent:[name stringByAppendingString:@".png"]];
    NSData *data = [NSData dataWithContentsOfFile:path];
    return data ? [UIImage imageWithData:data] : nil;
}

#pragma mark - Panels and the player's layout

- (void)setPanelMap:(uint32_t)map {
    if (map == 0) {
        map = TouchPanelDefaultMap;
    }
    if (map == _panelMap) {
        return;
    }
    _panelMap = map;
    [self arrangeButtons];
    [self setNeedsLayout];
}

- (TouchCustomLayout *)custom {
    return self.customLayout;
}

- (void)setCustom:(TouchCustomLayout *)custom {
    self.customLayout = custom ?: [[TouchCustomLayout alloc] init];
    for (UIButton *btn in self.buttons) {
        [self styleButton:btn pressed:[self.currentlyPressedButtons containsObject:btn]];
    }
    [self applyVisibility];
    [self arrangeButtons];
}

- (void)saveCustom {
    [self.customLayout saveForLayout:self.layout];
}

- (void)setEditing:(BOOL)editing {
    _editing = editing;
    [self releaseAllButtons];
    // A finger already on the d-pad or a stick keeps reaching it: centred,
    // and kept so while editing (dPad:didChangeDirection:, joystick:didMoveX:y:).
    // Without their controller yet, nothing was ever held.
    if (virtualJoystick != NULL) {
        [self.dPadView resetDPad];
        [self.leftJoystickView resetHandle];
        [self.rightJoystickView resetHandle];
    }
    [self resetHideTimer];
}

// Whether v shows: neither it nor a view it is in, up to this one, hidden.
- (BOOL)isShown:(UIView *)v {
    for (UIView *p = v; p && p != self; p = p.superview) {
        if (p.hidden) {
            return NO;
        }
    }
    return v != nil;
}

- (BOOL)rectOverlapsControls:(CGRect)rect {
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS; i++) {
        CGRect e = [self elementRect:i];
        if (!CGRectIsNull(e) && CGRectIntersectsRect(e, rect)) {
            return YES;
        }
    }
    UIView *sticks[2] = {self.leftJoystickView, self.rightJoystickView};
    for (int i = 0; i < 2; i++) {
        if ([self isShown:sticks[i]] && CGRectIntersectsRect(rect, [self convertRect:sticks[i].bounds fromView:sticks[i]])) {
            return YES;
        }
    }
    return NO;
}

- (CGRect)elementRect:(int)i {
    UIView *v = [self elementView:i];
    if (![self isShown:v]) {
        return CGRectNull;
    }
    // Takes its transform: where it is drawn.
    return [self convertRect:v.bounds fromView:v];
}

- (int)elementAtPoint:(CGPoint)point {
    int best = -1;
    CGFloat bestDist = CGFLOAT_MAX;
    for (int i = 0; i < TOUCH_EDIT_ELEMENTS; i++) {
        CGRect r = [self elementRect:i];
        if (CGRectIsNull(r) || !CGRectContainsPoint(r, point)) {
            continue;
        }
        CGFloat dx = CGRectGetMidX(r) - point.x, dy = CGRectGetMidY(r) - point.y;
        CGFloat d = dx * dx + dy * dy;
        if (d < bestDist) {
            best = i;
            bestDist = d;
        }
    }
    return best;
}

- (BOOL)layoutPlace:(int)i centre:(CGPoint *)centre size:(CGFloat *)size {
    if (i < 0 || i >= TOUCH_EDIT_ELEMENTS || !_placeKnown[i]) {
        return NO;
    }
    if (centre) {
        *centre = _placeCentre[i];
    }
    if (size) {
        *size = _placeSize[i];
    }
    return YES;
}

#pragma mark - DPadView Delegate
- (void)dPad:(DPadView *)dPad didChangeDirection:(DPadDirection)direction {
    if (self.editing) {
        // Held from before the editor opened: centred.
        direction = DPadDirectionNeutral;
    }
    [self initVirtualJoystick];
    if (virtualJoystick == NULL) {
        return;
    }

    // Dispatch as POV Hat 0 (Primary mapping for I.K.E.M.E.N-Go joystick reader)
    Uint8 hatValue = SDL_HAT_CENTERED;
    if (direction & DPadDirectionUp)    hatValue |= SDL_HAT_UP;
    if (direction & DPadDirectionDown)  hatValue |= SDL_HAT_DOWN;
    if (direction & DPadDirectionLeft)  hatValue |= SDL_HAT_LEFT;
    if (direction & DPadDirectionRight) hatValue |= SDL_HAT_RIGHT;
    
    SDL_JoystickSetVirtualHat(virtualJoystick, 0, hatValue);

    // Dispatch as GameController DPad Buttons (Fallback mapping)
    SDL_JoystickSetVirtualButton(virtualJoystick, SDL_CONTROLLER_BUTTON_DPAD_UP,
                                 (direction & DPadDirectionUp) ? SDL_PRESSED : SDL_RELEASED);
    SDL_JoystickSetVirtualButton(virtualJoystick, SDL_CONTROLLER_BUTTON_DPAD_DOWN,
                                 (direction & DPadDirectionDown) ? SDL_PRESSED : SDL_RELEASED);
    SDL_JoystickSetVirtualButton(virtualJoystick, SDL_CONTROLLER_BUTTON_DPAD_LEFT,
                                 (direction & DPadDirectionLeft) ? SDL_PRESSED : SDL_RELEASED);
    SDL_JoystickSetVirtualButton(virtualJoystick, SDL_CONTROLLER_BUTTON_DPAD_RIGHT,
                                 (direction & DPadDirectionRight) ? SDL_PRESSED : SDL_RELEASED);
}

@end
