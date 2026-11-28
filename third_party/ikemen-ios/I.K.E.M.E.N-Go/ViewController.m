//
//  ViewController.m
//  I.K.E.M.E.N-Go
//
//  Created by Jesuszilla on 8/24/26.
//

#import "GamepadInputs.h"
#import "ViewController.h"
#import "TouchOverlayView.h"
#import "TouchOverlayViewController.h"
#import "AnalogJoystickView.h"
#import <Foundation/Foundation.h>
#import <GameController/GameController.h>
#import <UniformTypeIdentifiers/UniformTypeIdentifiers.h>
#import "zlib.h"
#import "ZipArchive.h"
#import "libikemen.h"
#import <SDL2/SDL.h>
#import "GoWindow.h"
#import "SDLWindowFix.h"
#import "TouchControls.h"

@interface ViewController ()
@property (nonatomic, strong) NSURL *assetsFolderURL;
@property (nonatomic, assign) BOOL securityScopeActive;
@property (nonatomic, assign) BOOL ikemenStarted;
@property (nonatomic, strong) UIDocumentPickerViewController *activePicker;
@property (nonatomic, strong) UIWindow *alertWindow;
@property (nonatomic, strong) TouchOverlayView *overlayView;
@property (nonatomic, strong) MetalContainerView *metalContainerView;
@end

@implementation ViewController

// Assets folder bookmark
static NSString * const AssetsFolderBookmarkKey = @"IKEMENAssetsFolderBookmark";
static NSString * const AssetsInstallMarkerName = @".ikemen-assets-version";
static NSString * const CurrentAssetsVersion = @"3";

// Game folder workaround shit
static NSString * const RestartFolderPickKey = @"ShouldDisplayRestartFolderPicker";

// The game folder found on its own (detectedGameFolder), as the Android app
// does (third_party/ikemen-droid GameFolder.java). A game folder says what it is
// with GameFolderMarkerName at its root, e.g.
//   {"id": "hdbz", "name": "Hyper DBZ", "build": "HDBZNakama2"}
// (id required: letters, digits, '.', '_', '-'; name and build optional). The
// app may carry a default, the IKEMENGameFolder dictionary in Info.plist
// (build.sh's GAME_FOLDER_CONFIG): {id, build, folders}.
static NSString * const GameFolderMarkerName = @"ikemen-game.json";
static NSString * const GameFolderConfigKey = @"IKEMENGameFolder";
static const unsigned long long GameFolderMaxJSON = 64 * 1024;
// How far below Documents a game folder may be (a zip unpacked there can put
// it two or three down), and how many folders one search looks at, at most.
static const NSUInteger GameFolderMaxDepth = 3;
static const NSInteger GameFolderMaxFolders = 4000;

// A trimmed, non-empty string, or nil.
static NSString *IkemenGameString(id value) {
    if (![value isKindOfClass:[NSString class]]) {
        return nil;
    }
    NSString *s = [(NSString *)value stringByTrimmingCharactersInSet:[NSCharacterSet whitespaceAndNewlineCharacterSet]];
    return s.length > 0 ? s : nil;
}

static BOOL IkemenValidGameId(NSString *s) {
    if (s.length == 0 || s.length > 64) {
        return NO;
    }
    NSCharacterSet *allowed = [NSCharacterSet characterSetWithCharactersInString:
        @"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"];
    return [s rangeOfCharacterFromSet:allowed.invertedSet].location == NSNotFound;
}

static BOOL IkemenValidFolderName(NSString *s) {
    return s.length > 0 && s.length <= 255
        && [s rangeOfString:@"/"].location == NSNotFound
        && ![s isEqualToString:@"."] && ![s isEqualToString:@".."];
}

// Where the default's folders list a name (any case), or NSNotFound.
static NSUInteger IkemenFolderRank(NSArray<NSString *> *folders, NSString *name) {
    for (NSUInteger i = 0; i < folders.count; i++) {
        if ([folders[i] caseInsensitiveCompare:name] == NSOrderedSame) {
            return i;
        }
    }
    return NSNotFound;
}

- (void)setupControllerListening {
    // Observe when a controller connects while the app is running
    [[NSNotificationCenter defaultCenter] addObserver:self
                                             selector:@selector(controllerDidConnect:)
                                                 name:GCControllerDidConnectNotification
                                               object:nil];

    // Observe when a controller disconnects
    [[NSNotificationCenter defaultCenter] addObserver:self
                                             selector:@selector(controllerDidDisconnect:)
                                                 name:GCControllerDidDisconnectNotification
                                               object:nil];
    
    NSTimer *timeoutTimer = [NSTimer timerWithTimeInterval:5.0
                                                   repeats:NO
                                                     block:^(NSTimer * _Nonnull timer) {
        NSLog(@"[GameController] 5-second discovery timeout reached. Stopping discovery and running engine.");
        [GCController stopWirelessControllerDiscovery];
        [self runIkemenGo];
    }];
    
    // Ensure timer fires even if UI/run loop mode shifts
    [[NSRunLoop currentRunLoop] addTimer:timeoutTimer forMode:NSRunLoopCommonModes];
}

- (void)controllerDidConnect:(NSNotification *)notification {
    GCController *controller = (GCController *)notification.object;
    NSLog(@"[GameController] CONNECTED: %@", controller.vendorName);
}

- (void)controllerDidDisconnect:(NSNotification *)notification {
    GCController *controller = (GCController *)notification.object;
    NSLog(@"[GameController] DISCONNECTED: %@", controller.vendorName);
}

- (UIInterfaceOrientationMask)supportedInterfaceOrientations {
    return IkemenOrientationIsLocked() ? IkemenLockedOrientationMask() : UIInterfaceOrientationMaskAll;
}

- (BOOL)shouldAutorotate {
    return !IkemenOrientationIsLocked();
}

- (BOOL)prefersHomeIndicatorAutoHidden {
    return YES;
}

// The game fills the screen, without the status bar.
- (BOOL)prefersStatusBarHidden {
    return YES;
}

- (UIRectEdge)preferredScreenEdgesDeferringSystemGestures {
    return UIRectEdgeAll;
}

- (void)viewDidLayoutSubviews {
    [super viewDidLayoutSubviews];
    for (UIView *view in self.view.subviews) {
        if ([view isKindOfClass:[MetalContainerView class]]) {
            self.metalContainerView = ((MetalContainerView*)view);
        }
        for (UIView *view2 in view.subviews) {
            if ([view2 isKindOfClass:[TouchOverlayView class]]) {
                self.overlayView = ((TouchOverlayView*)view2);
                break;
            }
        }
    }
}

- (void)viewWillTransitionToSize:(CGSize)size withTransitionCoordinator:(id<UIViewControllerTransitionCoordinator>)coordinator {
    [super viewWillTransitionToSize:size withTransitionCoordinator:coordinator];
    
    // I tried everything, damn this bug got hands
    CGFloat scale = self.view.window.screen.nativeScale;
    CGSize boundsSize = self.view.bounds.size;
    CGSize newDrawableSize = CGSizeMake(boundsSize.width * scale, boundsSize.height * scale);
    CGRect newFrame = CGRectMake(self.view.bounds.origin.x, self.view.bounds.origin.y, newDrawableSize.width, newDrawableSize.height);
    self.metalContainerView.frame = newFrame;
    self.metalContainerView.metalLayer.frame = newFrame;
    self.metalContainerView.metalLayer.contentsScale = scale;
    self.metalContainerView.metalLayer.drawableSize = newDrawableSize;
    
    [_metalContainerView setNeedsLayout];
    [_overlayView setNeedsLayout];
}

- (void)viewDidLoad {
    [super viewDidLoad];
    self.definesPresentationContext = YES;
    IkemenLockOrientationToCurrent(); // lock orientation to boot to band-aid controls and Metal view, damn this bug got hands
}

- (void)viewDidAppear:(BOOL)animated {
    [super viewDidAppear:animated];
    
    // Elevate the host window above SDL
    if (self.view.window) {
        self.view.window.windowLevel = UIWindowLevelNormal + 1.0f;
        if (@available(iOS 16.0, *)) {
            UIWindowScene *scene = self.view.window.windowScene;
            NSLog(@"[SceneGeometry] effectiveGeometry.interfaceOrientation=%d activationState=%ld",
                  (int)scene.effectiveGeometry.interfaceOrientation,
                  (long)scene.activationState);
        }
    }
    
    UIWindow *sdlWindow = IkemenGetSDLWindow();
    NSLog(@"[WindowLevels] host=%f sdl=%f hostIsKey=%d sdlIsKey=%d",
          self.view.window.windowLevel,
          sdlWindow.windowLevel,
          self.view.window.isKeyWindow,
          sdlWindow.isKeyWindow);

    // Don't start the engine again if it's already been
    if (self.ikemenStarted) {
        return;
    }
    
    // Simulator test runs name their game folder instead of picking one.
    if ([self useTestAssetsFolder]) {
        [self prepareAssetsAndRun];
        return;
    }

    // Get whether or not we should display the folder picker now.
    NSUserDefaults *defaults = [NSUserDefaults standardUserDefaults];
    BOOL shouldPickFolder = [defaults boolForKey:RestartFolderPickKey];
    BOOL didRestoreAssetsFolder = [self restoreAssetsFolder];

    // Must do this here (we shouldn't present the asset folder picker before the view is ready)
    if (didRestoreAssetsFolder && !shouldPickFolder) {
        [self prepareAssetsAndRun];
    } else if (!shouldPickFolder && [self useDetectedAssetsFolder]) {
        // A marked game folder in the app's Documents: no picker.
        [self prepareAssetsAndRun];
    } else {
        // Reset the value now
        if (shouldPickFolder) {
            [defaults setBool:NO forKey:RestartFolderPickKey];
            [defaults synchronize];
        }
        // NOW ask the user for the folder
        [self presentAssetsFolderPicker];
    }
}

- (BOOL)beginAccessingAssetsFolder {
    if (_securityScopeActive) {
        return YES;
    }
    
    self.securityScopeActive = [_assetsFolderURL startAccessingSecurityScopedResource];
    
    return _securityScopeActive;
}

- (BOOL)stopAccessingAssetsFolder {
    if (!_securityScopeActive) {
        return YES;
    }
    
    [_assetsFolderURL stopAccessingSecurityScopedResource];
    self.securityScopeActive = NO;
    
    return !_securityScopeActive;
}

- (NSURL *)assetInstallMarkerURL:(NSURL *)folderURL {
    return [folderURL URLByAppendingPathComponent:AssetsInstallMarkerName];
}

- (void)markAssetInstallationCompleteAtURL:(NSURL *)folderURL {
    NSURL *markerURL = [self assetInstallMarkerURL:folderURL];
    [CurrentAssetsVersion writeToURL:markerURL atomically:YES encoding:NSUTF8StringEncoding error:nil];
}

- (BOOL)isFirstAssetInstallationAtURL:(NSURL *)folderURL {
    if (!folderURL) {
        return YES;
    }
    return ![[NSFileManager defaultManager] fileExistsAtPath:[self assetInstallMarkerURL:folderURL].path];
}

// Determines if the manifest needs updating before checking external/script
- (BOOL)assetInstallationNeedsUpdateAtURL:(NSURL *)folderURL {
    NSURL *markerURL = [self assetInstallMarkerURL:folderURL];
    NSString *installedVersion = [NSString stringWithContentsOfURL:markerURL encoding:NSUTF8StringEncoding error:nil];
    return ![installedVersion isEqualToString:CurrentAssetsVersion];
}

- (void)presentAssetsFolderPicker {
    if (_ikemenStarted) {
        for (UIView *view in self.view.subviews) {
            for (UIView *view2 in view.subviews) {
                if ([view2 isKindOfClass:[TouchOverlayView class]]) {
                    self.overlayView = ((TouchOverlayView*)view2);
                }
            }
        }
        NSString *msg = NSLocalizedString(@"engineRestartMsg", @"Engine restart message");
        NSString *title = NSLocalizedString(@"engineRestartTitle", @"Engine restart title");
//        UIAlertController *restartAlert = [UIAlertController alertControllerWithTitle:title message:msg preferredStyle:UIAlertControllerStyleAlert];
        
        // Get the damn scene
        UIWindowScene *scene = self.view.window.windowScene;
        if (!scene) {
            for (UIScene *s in [UIApplication sharedApplication].connectedScenes) {
                if (s.activationState == UISceneActivationStateForegroundActive && [s isKindOfClass:[UIWindowScene class]]) {
                    scene = (UIWindowScene *)s;
                    break;
                }
            }
        }

        // Create a dedicated alert UIWindow elevated high above all SDL and host layers
        self.alertWindow = [[UIWindow alloc] initWithWindowScene:scene];
        self.alertWindow.windowLevel = UIWindowLevelAlert + 1000.0;
        
        UIViewController *alertVC = [[UIViewController alloc] init];
        alertVC.view.backgroundColor = [UIColor clearColor];
        self.alertWindow.rootViewController = alertVC;
        
        [self.alertWindow makeKeyAndVisible];
        
        // Create a custom modal view instead of UIAlertController to bypass GCD-based UIAlertAction dispatch. Tired of this crap.
        CGRect centerFrame = CGRectMake(self.alertWindow.frame.size.width/2 - 150, self.alertWindow.frame.size.height/2 - 100, 300, 200);
        UIView *customAlertView = [[UIView alloc] initWithFrame:centerFrame];
        customAlertView.backgroundColor = [UIColor colorWithRed:0.4 green:0.4 blue:0.4 alpha:0.8];
        customAlertView.layer.cornerRadius = 14.0;
        customAlertView.clipsToBounds = YES;
        
        UILabel *titleLabel = [[UILabel alloc] initWithFrame:CGRectMake(0, 0, 300, 45)];
        [titleLabel setTextAlignment:NSTextAlignmentCenter];
        [titleLabel setText:title];
        titleLabel.backgroundColor = [UIColor colorWithRed:0.25 green:0.25 blue:0.25 alpha:0.8];
        titleLabel.layer.maskedCorners = kCALayerMinXMinYCorner | kCALayerMaxXMinYCorner;
        titleLabel.layer.cornerRadius = 14.0;
        titleLabel.clipsToBounds = YES;
        
        UILabel *msgLabel = [[UILabel alloc] initWithFrame:CGRectMake(8, 8, 286, 200)];
        [msgLabel setLineBreakMode:NSLineBreakByWordWrapping];
        [msgLabel setNumberOfLines:5];
        [msgLabel setText:msg];
        
        UIButton *cancelButton = [UIButton buttonWithType:UIButtonTypeSystem];
        [cancelButton setTitle:NSLocalizedString(@"cancelStr", "Cancel command name") forState:UIControlStateNormal];
        cancelButton.backgroundColor = [UIColor colorWithRed:0.25 green:0.25 blue:0.25 alpha:0.8];
        cancelButton.frame = CGRectMake(0, 160, 150, 40);
        cancelButton.layer.maskedCorners = kCALayerMinXMaxYCorner;
        cancelButton.layer.cornerRadius = 14.0;
        cancelButton.clipsToBounds = YES;
        
        UIButton *exitButton = [UIButton buttonWithType:UIButtonTypeSystem];
        [exitButton setTitle:NSLocalizedString(@"exitStr", "Exit command name") forState:UIControlStateNormal];
        exitButton.backgroundColor = [UIColor colorWithRed:0.25 green:0.25 blue:0.25 alpha:0.8];
        exitButton.frame = CGRectMake(150, 160, 150, 40);
        exitButton.layer.maskedCorners = kCALayerMaxXMaxYCorner;
        exitButton.layer.cornerRadius = 14.0;
        exitButton.clipsToBounds = YES;
        
        // These will execute without GCD interference
        [exitButton addTarget:self action:@selector(handleExit:) forControlEvents:UIControlEventTouchUpInside];
        [cancelButton addTarget:self action:@selector(handleCancel:) forControlEvents:UIControlEventTouchUpInside];

        [alertVC.view addSubview:customAlertView];
        [customAlertView addSubview:titleLabel];
        [customAlertView addSubview:msgLabel];
        [customAlertView addSubview:exitButton];
        [customAlertView addSubview:cancelButton];
        
//        [restartAlert addAction:[UIAlertAction actionWithTitle:NSLocalizedString(@"cancelStr", @"Cancel command name") style:UIAlertActionStyleCancel handler:^(UIAlertAction *action) {
//            cleanupAlertWindow();
//            touchOverlaySubview.hidden = NO;
//            touchOverlaySubview.userInteractionEnabled = YES;
//            [touchOverlaySubview.window makeKeyAndVisible];
//            [touchOverlaySubview resetHideTimer];
//        }]];
//        [restartAlert addAction:[UIAlertAction actionWithTitle:NSLocalizedString(@"exitStr", @"Exit command name") style:UIAlertActionStyleDefault handler:^(UIAlertAction *action) {
//            cleanupAlertWindow();
//            NSUserDefaults *defaults = [NSUserDefaults standardUserDefaults];
//            [defaults setBool:YES forKey:RestartFolderPickKey];
//            [defaults synchronize];
//            [self stopIkemenEngine];
//        }]];
        
//        [alertVC presentViewController:restartAlert animated:NO completion:^{
//            NSLog(@"[SUCCESS] Alert completion fired cleanly on dedicated window!");
//        }];
//        UIViewController *topVC = self.view.window.rootViewController;
//        while (topVC.presentedViewController) {
//            topVC = topVC.presentedViewController;
//        }
//        [topVC presentViewController:restartAlert animated:NO completion:nil];
        return;
    } else {
        UIDocumentPickerViewController *picker = [[UIDocumentPickerViewController alloc] initForOpeningContentTypes:@[
            UTTypeFolder
        ]];
        picker.allowsMultipleSelection = NO;
        picker.delegate = self;
        [self presentViewController:picker animated:YES completion:nil];
    }
}

- (void)handleExit:(id)sender {
    NSUserDefaults *defaults = [NSUserDefaults standardUserDefaults];
    [defaults setBool:YES forKey:RestartFolderPickKey];
    [defaults synchronize];
    
    // Explicitly process or clean up on the current RunLoop
    CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, ^{
        self.alertWindow.hidden = YES;
        self.alertWindow = nil;
    });
    
    [self stopIkemenEngine];
}

- (void)handleCancel:(id)sender {
    if (self.overlayView) {
        self.overlayView.hidden = NO;
        self.overlayView.userInteractionEnabled = YES;
        [self.overlayView.window makeKeyAndVisible];
        [self.overlayView resetHideTimer];
    }
    
    // Explicitly process or clean up on the current RunLoop
    CFRunLoopPerformBlock(CFRunLoopGetMain(), kCFRunLoopCommonModes, ^{
        self.alertWindow.hidden = YES;
        self.alertWindow = nil;
    });
}

// Test hook, iOS Simulator builds only (TARGET_OS_SIMULATOR): device builds,
// the released IPA among them, never compile it. When the app is launched with
// IKEMEN_TEST_GAME_FOLDER in its environment (`SIMCTL_CHILD_IKEMEN_TEST_GAME_FOLDER=...
// xcrun simctl launch`, see .github/workflows/ios-simulator.yml), that folder is
// the game folder: an absolute path, or one relative to the app's Documents. It
// needs no security scope, like the fallback folder below. No picker opens, and
// the saved bookmark is left alone.
- (BOOL)useTestAssetsFolder {
#if TARGET_OS_SIMULATOR
    NSString *folder = NSProcessInfo.processInfo.environment[@"IKEMEN_TEST_GAME_FOLDER"];
    if (folder.length == 0) {
        return NO;
    }
    NSFileManager *fm = [NSFileManager defaultManager];
    if (!folder.isAbsolutePath) {
        NSURL *documents = [fm URLForDirectory:NSDocumentDirectory inDomain:NSUserDomainMask appropriateForURL:nil create:YES error:nil];
        folder = [documents URLByAppendingPathComponent:folder isDirectory:YES].path;
    }
    NSError *error = nil;
    if (![fm createDirectoryAtPath:folder withIntermediateDirectories:YES attributes:nil error:&error]) {
        NSLog(@"[IkemenTest] Could not create the test game folder %@: %@", folder, error);
        return NO;
    }
    NSLog(@"[IkemenTest] Test game folder: %@", folder);
    [self stopAccessingAssetsFolder];
    self.assetsFolderURL = [NSURL fileURLWithPath:folder isDirectory:YES];
    self.securityScopeActive = NO;
    return YES;
#else
    return NO;
#endif
}

// The game folder's marker as {id, build} (build may be @""), or nil when dir
// has none that reads.
- (NSDictionary<NSString *, NSString *> *)gameMarkerAtURL:(NSURL *)dir {
    NSURL *url = [dir URLByAppendingPathComponent:GameFolderMarkerName isDirectory:NO];
    NSDictionary<NSFileAttributeKey, id> *attrs = [[NSFileManager defaultManager] attributesOfItemAtPath:url.path error:nil];
    if (!attrs || ![attrs.fileType isEqualToString:NSFileTypeRegular] || attrs.fileSize > GameFolderMaxJSON) {
        return nil;
    }
    NSData *data = [NSData dataWithContentsOfURL:url];
    if (!data) {
        return nil;
    }
    id json = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
    if (![json isKindOfClass:[NSDictionary class]]) {
        return nil;
    }
    NSString *gameId = IkemenGameString(((NSDictionary *)json)[@"id"]);
    if (!IkemenValidGameId(gameId)) {
        return nil;
    }
    NSString *build = IkemenGameString(((NSDictionary *)json)[@"build"]);
    return @{ @"id": gameId, @"build": build ?: @"" };
}

// Adds dir to found (and its marker, or NSNull, to markers) if it's a game
// folder: its marker reads, or folders names it and it has a data folder.
- (BOOL)addGameFolder:(NSURL *)dir folders:(NSArray<NSString *> *)folders
                found:(NSMutableArray<NSURL *> *)found markers:(NSMutableArray *)markers {
    NSDictionary *marker = [self gameMarkerAtURL:dir];
    if (!marker) {
        BOOL isDirectory = NO;
        NSString *dataPath = [dir URLByAppendingPathComponent:@"data" isDirectory:YES].path;
        BOOL named = IkemenFolderRank(folders, dir.lastPathComponent) != NSNotFound
            && [[NSFileManager defaultManager] fileExistsAtPath:dataPath isDirectory:&isDirectory] && isDirectory;
        if (!named) {
            return NO;
        }
    }
    [found addObject:dir];
    [markers addObject:marker ?: (id)[NSNull null]];
    return YES;
}

// The game folders below dir, up to GameFolderMaxDepth down, by name, depth
// first; the folders inside a game folder aren't searched, nor hidden ones.
- (void)findGameFoldersIn:(NSURL *)dir depth:(NSUInteger)depth folders:(NSArray<NSString *> *)folders
                    found:(NSMutableArray<NSURL *> *)found markers:(NSMutableArray *)markers
                   budget:(NSInteger *)budget {
    if (depth > GameFolderMaxDepth) {
        return;
    }
    NSArray<NSURL *> *children = [[NSFileManager defaultManager] contentsOfDirectoryAtURL:dir
                                                               includingPropertiesForKeys:@[NSURLIsDirectoryKey]
                                                                                  options:NSDirectoryEnumerationSkipsHiddenFiles
                                                                                    error:nil];
    children = [children sortedArrayUsingComparator:^NSComparisonResult(NSURL *a, NSURL *b) {
        return [a.lastPathComponent compare:b.lastPathComponent];
    }];
    for (NSURL *child in children) {
        NSNumber *isDirectory = nil;
        if (![child getResourceValue:&isDirectory forKey:NSURLIsDirectoryKey error:nil] || !isDirectory.boolValue) {
            continue;
        }
        if (--(*budget) < 0) {
            return;
        }
        if (![self addGameFolder:child folders:folders found:found markers:markers]) {
            [self findGameFoldersIn:child depth:depth + 1 folders:folders found:found markers:markers budget:budget];
        }
    }
}

// The game folder, found without asking: the app's Documents (which the Files
// app shows as On My iPhone > I.K.E.M.E.N-Go, UIFileSharingEnabled), or a folder
// up to three below it, whose marker reads, or such a folder that the default's
// folders name and that has a data folder. Then narrowed down, as on Android: the default's
// id, its build, the folders whose external/script equals the app's, the
// default's order of folder names. Each step that would leave none is skipped,
// except the id. Returns the one folder left, or nil when none or several are.
- (NSURL *)detectedGameFolder {
    NSFileManager *fm = [NSFileManager defaultManager];
    NSURL *documents = [fm URLForDirectory:NSDocumentDirectory inDomain:NSUserDomainMask appropriateForURL:nil create:YES error:nil];
    if (!documents) {
        return nil;
    }

    NSDictionary *config = [[NSBundle mainBundle] objectForInfoDictionaryKey:GameFolderConfigKey];
    if (![config isKindOfClass:[NSDictionary class]]) {
        config = nil;
    }
    NSString *wantId = IkemenGameString(config[@"id"]);
    if (!IkemenValidGameId(wantId)) {
        wantId = nil;
    }
    NSString *wantBuild = IkemenGameString(config[@"build"]);
    NSMutableArray<NSString *> *folders = [NSMutableArray array];
    id listed = config[@"folders"];
    if ([listed isKindOfClass:[NSArray class]]) {
        for (id name in (NSArray *)listed) {
            if ([name isKindOfClass:[NSString class]] && IkemenValidFolderName(name)) {
                [folders addObject:name];
            }
        }
    }

    // Documents itself, else the folders below it, by name.
    NSMutableArray<NSURL *> *found = [NSMutableArray array];
    NSMutableArray *markers = [NSMutableArray array]; // a marker, or NSNull for a named folder
    if (![self addGameFolder:documents folders:@[] found:found markers:markers]) {
        NSInteger budget = GameFolderMaxFolders;
        [self findGameFoldersIn:documents depth:1 folders:folders found:found markers:markers budget:&budget];
    }

    NSMutableArray<NSNumber *> *left = [NSMutableArray array];
    for (NSUInteger i = 0; i < found.count; i++) {
        NSDictionary *marker = markers[i] == [NSNull null] ? nil : markers[i];
        if (!wantId || !marker || [wantId caseInsensitiveCompare:marker[@"id"]] == NSOrderedSame) {
            [left addObject:@(i)];
        }
    }
    if (left.count > 1 && wantBuild) {
        NSMutableArray<NSNumber *> *same = [NSMutableArray array];
        for (NSNumber *i in left) {
            NSDictionary *marker = markers[i.unsignedIntegerValue] == [NSNull null] ? nil : markers[i.unsignedIntegerValue];
            if (marker && [wantBuild isEqualToString:marker[@"build"]]) {
                [same addObject:i];
            }
        }
        if (same.count > 0) {
            left = same;
        }
    }
    if (left.count > 1) {
        NSMutableArray<NSNumber *> *match = [NSMutableArray array];
        for (NSNumber *i in left) {
            if (![self scriptFileDiffersFromBundleAtDestinationURL:found[i.unsignedIntegerValue]]) {
                [match addObject:i];
            }
        }
        if (match.count > 0) {
            left = match;
        }
    }
    if (left.count > 1 && folders.count > 0) {
        NSUInteger best = NSNotFound;
        for (NSNumber *i in left) {
            best = MIN(best, IkemenFolderRank(folders, found[i.unsignedIntegerValue].lastPathComponent));
        }
        if (best != NSNotFound) {
            NSMutableArray<NSNumber *> *first = [NSMutableArray array];
            for (NSNumber *i in left) {
                if (IkemenFolderRank(folders, found[i.unsignedIntegerValue].lastPathComponent) == best) {
                    [first addObject:i];
                }
            }
            left = first;
        }
    }

    NSURL *chosen = left.count == 1 ? found[left.firstObject.unsignedIntegerValue] : nil;
    NSLog(@"[GameFolder] Found %lu marked or named folder(s) in %@: %@", (unsigned long)found.count,
          documents.path, [[found valueForKey:@"lastPathComponent"] componentsJoinedByString:@", "]);
    if (chosen) {
        NSLog(@"[GameFolder] Using %@", chosen.path);
    } else {
        NSLog(@"[GameFolder] None to use on its own: asking the player");
    }
    return chosen;
}

// Plays from the folder detectedGameFolder finds, if any. It's in the app's
// own sandbox, so it needs no security scope or bookmark, and it's looked for
// again at every start: the app's container path can change between updates.
- (BOOL)useDetectedAssetsFolder {
    NSURL *folder = [self detectedGameFolder];
    if (!folder) {
        return NO;
    }
    [self stopAccessingAssetsFolder];
    self.assetsFolderURL = folder;
    self.securityScopeActive = NO;
    return YES;
}

// User still didn't pick a folder? PICK FOR THEM.
- (void)useFallbackAssetsFolder {
    NSFileManager *fm = [NSFileManager defaultManager];
    NSURL *appSupport = [fm URLForDirectory:NSApplicationSupportDirectory
                                   inDomain:NSUserDomainMask
                          appropriateForURL:nil
                                     create:YES error:nil];
    NSURL *folderURL = [appSupport URLByAppendingPathComponent:@"assets" isDirectory:YES];
    NSError *error = nil;
    if (![fm createDirectoryAtURL:folderURL withIntermediateDirectories:YES attributes:nil error:&error]) {
        NSLog(@"Could not create fallback assets directory: %@", error);
        return;
    }
    self.assetsFolderURL = folderURL;
    self.securityScopeActive = NO;
}

- (void)runIkemenGo {
    if (_ikemenStarted || !_assetsFolderURL) {
        return;
    }

    const char *path =
        _assetsFolderURL.path.fileSystemRepresentation;

    if (!path) {
        NSLog(@"Assets folder has no filesystem path");
        return;
    }

    // argv[3] is the terminating NULL pointer.
    char **argv = calloc(4, sizeof(char *));
    if (!argv) {
        NSLog(@"Failed to allocate argv");
        return;
    }

    argv[0] = strdup("ikemen-go");
    argv[1] = strdup("--assets");
    argv[2] = strdup(path);
    argv[3] = NULL;

    if (!argv[0] || !argv[1] || !argv[2]) {
        for (int i = 0; i < 3; i++) {
            free(argv[i]);
        }
        free(argv);

        NSLog(@"Failed to allocate command-line arguments");
        return;
    }

    // Now start our SDL code
    self.ikemenStarted = YES;
    dispatch_async(dispatch_get_main_queue(), ^{
        SDL_SetMainReady();
        
        NSString *dbPath = [[NSURL fileURLWithPath:@"external/gamecontrollerdb.txt" relativeToURL:self.assetsFolderURL] path];
        if ([[NSFileManager defaultManager] fileExistsAtPath:dbPath]) {
            SDL_SetHint(SDL_HINT_GAMECONTROLLERCONFIG_FILE, [dbPath UTF8String]);
        }

        // ENABLE Apple's native controller subsystem (MFi)
        SDL_SetHint(SDL_HINT_JOYSTICK_MFI, "1");
        
        // Keep background events allowed
        SDL_SetHint(SDL_HINT_JOYSTICK_ALLOW_BACKGROUND_EVENTS, "1");

        // Force button labels mapping
        SDL_SetHint(SDL_HINT_GAMECONTROLLER_USE_BUTTON_LABELS, "1");

        // The game's commands for the touch controls (TouchControls.h)
        IkemenSetAppMessageHandler((void *)IkemenTouchControlsMessage);

        // Start SDL_main
        self.overlayView.sdlWasInit = YES;
        int result = SDL_main(3, argv);
        (void)result;

        self.ikemenStarted = NO;
        [self stopAccessingAssetsFolder];

        for (int i = 0; i < 3; i++) {
            free(argv[i]);
        }
        free(argv);
    });
}


- (void)prepareAssetsAndRun {
    BOOL isFirstRun = [self isFirstAssetInstallationAtURL:_assetsFolderURL];
    
    BOOL needsExtraction = isFirstRun || [self assetInstallationNeedsUpdateAtURL:_assetsFolderURL] || [self scriptFileDiffersFromBundleAtDestinationURL:_assetsFolderURL];
    
    // Check if the contents of the included external/script dir differ
    if (needsExtraction) {
        NSLog(@"Now (re?)-extracting included engine files...");
        NSString *msg;
        NSString *title;
        
        // Get the right dialog messages
        if (isFirstRun) {
            msg = NSLocalizedString(@"firstRunDialogMsg", @"First run dialog message");
            title = NSLocalizedString(@"firstRunDialogTitle", @"First run dialog title");
        } else {
            msg = NSLocalizedString(@"updatingFilesMsg", @"Update files dialog message");
            title = NSLocalizedString(@"updatingFilesTitle", @"Update files dialog title");
        }
        
        UIAlertController *loading = [UIAlertController alertControllerWithTitle:title message:msg preferredStyle:UIAlertControllerStyleAlert];
        UIActivityIndicatorView *spinner = [[UIActivityIndicatorView alloc] initWithActivityIndicatorStyle:UIActivityIndicatorViewStyleMedium];
        spinner.translatesAutoresizingMaskIntoConstraints = NO;
        [spinner startAnimating];
        [loading.view addSubview:spinner];
        [NSLayoutConstraint activateConstraints:@[
            [spinner.centerXAnchor constraintEqualToAnchor:loading.view.centerXAnchor],
            [spinner.bottomAnchor constraintEqualToAnchor:loading.view.bottomAnchor constant:-20]
        ]];
        [self presentViewController:loading animated:YES completion:nil];
        
        dispatch_async(dispatch_get_global_queue(QOS_CLASS_UTILITY, 0), ^{
            NSError *error = nil;
            BOOL success = [self extractZipAssetsToURL:self.assetsFolderURL error:&error];
            
            dispatch_async(dispatch_get_main_queue(), ^{
                [loading dismissViewControllerAnimated:YES completion:^{
                    if (!success) {
                        NSLog(@"Asset extraction failed: %@", error);
                        NSString *title = NSLocalizedString(@"extractionErrorTitle", @"Extraction failure dialog title");
                        UIAlertController *fail = [UIAlertController alertControllerWithTitle:title message:error.localizedDescription preferredStyle:UIAlertControllerStyleAlert];
                        
                        [fail addAction:[UIAlertAction actionWithTitle:NSLocalizedString(@"exitStr", @"Exit command name") style:UIAlertActionStyleDefault handler:nil]];
                        [self presentViewController:fail animated:YES completion:nil];
                        return;
                    }
                    
                    [self markAssetInstallationCompleteAtURL:self.assetsFolderURL];
                    [self setupControllerListening];
//                    [self runIkemenGo];
                }];
            });
        });
    } else {
        [self setupControllerListening];
//        [self runIkemenGo];
    }
}

- (void)documentPicker:(UIDocumentPickerViewController *)controller didPickDocumentsAtURLs:(NSArray<NSURL *> *)urls {
    NSURL *folderURL = urls.firstObject;
    if (![self saveBookmarkForURL:folderURL]) {
        if (folderURL && [self isInAppDocuments:folderURL]) {
            // A folder in the app's own Documents needs no security scope.
            self.assetsFolderURL = folderURL;
            self.securityScopeActive = NO;
        } else if (![self useDetectedAssetsFolder]) {
            [self useFallbackAssetsFolder];
        }
    }
    
    [self prepareAssetsAndRun];
}

- (void)documentPickerWasCancelled:(UIDocumentPickerViewController *)controller {
    // Cancelled: the folder in use before (a bookmark restored), else the one
    // found by its marker, else the app's fallback folder.
    if (!self.assetsFolderURL && ![self useDetectedAssetsFolder]) {
        [self useFallbackAssetsFolder];
    }
    [self prepareAssetsAndRun];
}

// Whether url is the app's Documents folder or inside it.
- (BOOL)isInAppDocuments:(NSURL *)url {
    NSURL *documents = [[NSFileManager defaultManager] URLForDirectory:NSDocumentDirectory inDomain:NSUserDomainMask
                                                     appropriateForURL:nil create:NO error:nil];
    if (!documents) {
        return NO;
    }
    NSString *base = documents.URLByResolvingSymlinksInPath.path.stringByStandardizingPath;
    NSString *path = url.URLByResolvingSymlinksInPath.path.stringByStandardizingPath;
    return [path isEqualToString:base] || [path hasPrefix:[base stringByAppendingString:@"/"]];
}

- (BOOL)crc32ForFileURL:(NSURL *)fileURL crc:(uint32_t *)outCRC size:(unsigned long long *)outSize error:(NSError **)error {
    NSFileHandle *file =
    [NSFileHandle fileHandleForReadingFromURL:fileURL
                                        error:error];
    
    if (file == nil) {
        return NO;
    }
    
    uint32_t crc = (uint32_t)crc32(0L, Z_NULL, 0);
    unsigned long long totalSize = 0;
    
    while (YES) {
        NSError *readError = nil;
        NSData *data = [file readDataUpToLength:1024 * 1024 error:&readError];
        
        if (readError != nil) {
            [file closeFile];
            
            if (error != NULL) {
                *error = readError;
            }
            
            return NO;
        }
        
        if (data.length == 0) {
            break;
        }
        
        crc = (uint32_t)crc32(crc, data.bytes, (uInt)data.length);
        
        totalSize += data.length;
    }
    
    [file closeFile];
    
    if (outCRC != NULL) {
        *outCRC = crc;
    }
    
    if (outSize != NULL) {
        *outSize = totalSize;
    }
    
    return YES;
}

- (BOOL)scriptFileDiffersFromBundleAtDestinationURL:(NSURL *)destinationURL {
    NSFileManager *fm = [NSFileManager defaultManager];
    
    // Get DefaultAssets.zip
    NSURL *zipURL = [[NSBundle mainBundle] URLForResource:@"DefaultAssets" withExtension:@"zip"];
    if (!zipURL) {
        NSLog(@"DefaultAssets.zip not found WTF YOU NEED THAT, STUPID ESE");
        return NO;
    }
    
    // Extract to tmp dir
    NSString *tmpPath = [NSTemporaryDirectory() stringByAppendingPathComponent:@"DefaultAssetsTmp"];
    [fm removeItemAtPath:tmpPath error:nil];
    
    BOOL didUnzip = [SSZipArchive unzipFileAtPath:zipURL.path toDestination:tmpPath];
    if (!didUnzip) {
        NSLog(@"DefaultAssets.zip not extractable. WTF did you do, holmes?!");
        return NO;
    }
    
    BOOL isDifferent = NO;
    NSURL *tmpScriptURL = [[NSURL fileURLWithPath:tmpPath] URLByAppendingPathComponent:@"external/script" isDirectory:YES];
    NSURL *dstScriptURL = [destinationURL URLByAppendingPathComponent:@"external/script" isDirectory:YES];
    
//    NSURL *tmpGCURL = [[NSURL fileURLWithPath:tmpPath] URLByAppendingPathComponent:@"external/gamecontrollerdb.txt" isDirectory:NO];
    NSURL *dstGCURL = [destinationURL URLByAppendingPathComponent:@"external/gamecontrollerdb.txt" isDirectory:NO];
    
    if (![fm fileExistsAtPath:dstScriptURL.path] || ![fm fileExistsAtPath:dstGCURL.path]) {
        isDifferent = YES;
    } else {
        NSDirectoryEnumerator<NSURL *> *enumerator = [fm enumeratorAtURL:tmpScriptURL includingPropertiesForKeys:@[NSURLIsDirectoryKey] options:0 errorHandler:nil];
        
        for (NSURL *tmpFileURL in enumerator) {
            NSNumber *fileIsDirectory = nil;
            
            if (![tmpFileURL getResourceValue:&fileIsDirectory forKey:NSURLIsDirectoryKey error:nil]) {
                continue;
            }
            
            if (fileIsDirectory.boolValue) {
                continue;
            }
            
            if (![[tmpFileURL.pathExtension lowercaseString] isEqualToString:@"lua"]) {
                continue;
            }
            
            NSString *relativePath = [tmpFileURL.path substringFromIndex:tmpScriptURL.path.length];
            
            if ([relativePath hasPrefix:@"/"]) {
                relativePath = [relativePath substringFromIndex:1];
            }
            
            NSURL *destinationFileURL = [dstScriptURL URLByAppendingPathComponent:relativePath];
            
            if (![fm fileExistsAtPath:destinationFileURL.path]) {
                NSLog(@"Missing extracted Lua file: %@", relativePath);
                isDifferent = YES;
                break;
            }
            
            uint32_t tmpCRC = 0;
            uint32_t dstCRC = 0;
            unsigned long long bundleSize = 0;
            unsigned long long destinationSize = 0;
            
            if (![self crc32ForFileURL:tmpFileURL crc:&tmpCRC size:&bundleSize error:nil]) {
                isDifferent = YES;
                break;
            }
            
            if (![self crc32ForFileURL:destinationFileURL crc:&dstCRC size:&destinationSize error:nil]) {
                isDifferent = YES;
                break;
            }
            
            if (bundleSize != destinationSize || tmpCRC != dstCRC) {
                NSLog(@"Changed Lua file: %@. Don't screw with it, K?", relativePath);
                isDifferent = YES;
                break;
            }
        }
    }
    
    // Remove the tmp dir now, we're done uhuhuhuhuhuhuh
    [fm removeItemAtPath:tmpPath error:nil];
    
    return isDifferent;
}

// Installs the bundled files in the game folder without touching the game's
// own, as the Android app's AssetExtractor does: external/script, which must
// match the engine, is always replaced; every other file is written only where
// the folder has none. A game's data (system.def, select.def, fight.def), its
// chars, stages, sounds and so on stay as they are, whatever triggered the
// extraction (first run, a new CurrentAssetsVersion, or changed scripts).
- (BOOL)extractZipAssetsToURL:(NSURL *)destinationFolderURL error:(NSError **)error {
    NSURL *zipURL = [[NSBundle mainBundle] URLForResource:@"DefaultAssets" withExtension:@"zip"];
    if (!zipURL) {
        if (error) {
            *error = [NSError errorWithDomain:@"IKEMENErrorDomain" code:404 userInfo:@{NSLocalizedDescriptionKey: @"DefaultAssets.zip not found in main bundle."}];
        }
        return NO;
    }
    
    [self beginAccessingAssetsFolder];
    
    // This runs off the main thread: its own file manager.
    NSFileManager *fm = [[NSFileManager alloc] init];
    NSString *tmpPath = [NSTemporaryDirectory() stringByAppendingPathComponent:@"DefaultAssetsInstall"];
    [fm removeItemAtPath:tmpPath error:nil];
    if (![SSZipArchive unzipFileAtPath:zipURL.path toDestination:tmpPath]) {
        if (error) {
            *error = [NSError errorWithDomain:@"IKEMENErrorDomain" code:500 userInfo:@{NSLocalizedDescriptionKey: @"SSZipArchive failed to extract DefaultAssets.zip"}];
        }
        return NO;
    }
    
    NSString *scriptDir = @"external/script/";
    NSError *firstError = nil;
    NSUInteger replaced = 0, added = 0, kept = 0;
    // Paths relative to the zip's root, as the game folder has them.
    NSDirectoryEnumerator<NSString *> *enumerator = [fm enumeratorAtPath:tmpPath];
    for (NSString *relativePath in enumerator) {
        if (relativePath.length == 0) {
            continue;
        }
        NSURL *srcURL = [NSURL fileURLWithPath:[tmpPath stringByAppendingPathComponent:relativePath]];
        NSURL *dstURL = [destinationFolderURL URLByAppendingPathComponent:relativePath];
        
        if ([enumerator.fileAttributes[NSFileType] isEqualToString:NSFileTypeDirectory]) {
            // Folders the game lacks, such as an empty external/mods.
            [fm createDirectoryAtURL:dstURL withIntermediateDirectories:YES attributes:nil error:nil];
            continue;
        }
        
        BOOL isScript = [relativePath hasPrefix:scriptDir];
        BOOL exists = [fm fileExistsAtPath:dstURL.path];
        if (exists && !isScript) {
            kept++;
            continue;
        }
        NSError *copyError = nil;
        [fm createDirectoryAtURL:[dstURL URLByDeletingLastPathComponent] withIntermediateDirectories:YES attributes:nil error:nil];
        if (exists && ![fm removeItemAtURL:dstURL error:&copyError]) {
            NSLog(@"Could not replace %@: %@", relativePath, copyError);
            firstError = firstError ?: copyError;
            continue;
        }
        if (![fm copyItemAtURL:srcURL toURL:dstURL error:&copyError]) {
            NSLog(@"Could not install %@: %@", relativePath, copyError);
            firstError = firstError ?: copyError;
            continue;
        }
        if (exists) {
            replaced++;
        } else {
            added++;
        }
    }
    [fm removeItemAtPath:tmpPath error:nil];
    NSLog(@"Bundled files: %lu scripts replaced, %lu added, %lu of the game's kept",
          (unsigned long)replaced, (unsigned long)added, (unsigned long)kept);
    
    if (firstError) {
        if (error) {
            *error = firstError;
        }
        return NO;
    }
    return YES;
}

- (BOOL)saveBookmarkForURL:(NSURL *)folderURL {
    // Don't leak security scope
    [self stopAccessingAssetsFolder];
    
    if (!folderURL) {
        return NO;
    }
    
    self.assetsFolderURL = folderURL;
    [self beginAccessingAssetsFolder];
    
    if (!_securityScopeActive) {
        NSLog(@"Could not access selected folder");
        return NO;
    }
    
    // Try to create the bookmark
    NSError *error = nil;
    NSData *bookmark = [folderURL bookmarkDataWithOptions:0 includingResourceValuesForKeys:nil relativeToURL:nil error:&error];
    
    if (!bookmark) {
        NSLog(@"Could not create bookmark: %@", error);
        [folderURL stopAccessingSecurityScopedResource];
        self.assetsFolderURL = nil;
        self.securityScopeActive = NO;
        return NO;
    }
    
    // Now save the bookmark
    [[NSUserDefaults standardUserDefaults] setObject:bookmark forKey:AssetsFolderBookmarkKey];
    return YES;
}

- (BOOL)restoreAssetsFolder {
    NSData *bookmark = [[NSUserDefaults standardUserDefaults] dataForKey:AssetsFolderBookmarkKey];
    
    if (!bookmark) {
        return NO;
    }
    
    BOOL isStale = NO;
    NSError *error = nil;
    
    NSURL *folderURL = [NSURL URLByResolvingBookmarkData:bookmark options:NSURLBookmarkResolutionWithoutUI relativeToURL:nil bookmarkDataIsStale:&isStale error:&error];
    
    if (!folderURL) {
        NSLog(@"Could not resolve assets bookmark: %@", error);
        return NO;
    }
    
    self.assetsFolderURL = folderURL;
    [self beginAccessingAssetsFolder];
    
    if (!_securityScopeActive) {
        NSLog(@"Could not reactivate folder access");
        return NO;
    }
    
    // Refresh the bookmark if iOS reports it's stale.
    if (isStale) {
        NSData *updatedBookmark = [folderURL bookmarkDataWithOptions:0 includingResourceValuesForKeys:nil relativeToURL:nil error:&error];
        if (updatedBookmark) {
            [[NSUserDefaults standardUserDefaults] setObject:updatedBookmark forKey:AssetsFolderBookmarkKey];
        }
    }
    
    return YES;
}

- (void)dealloc {
    if (self.securityScopeActive) {
        [self stopAccessingAssetsFolder];
    }
}

- (void)stopIkemenEngine {
    if (!_ikemenStarted) {
        return;
    }
    
    // Push SDL_QUIT event to cleanly break out of SDL_main
    SDL_Event event;
    event.type = SDL_QUIT;
    SDL_PushEvent(&event);
}

- (void)touchOverlayDidTapGameFolder:(TouchOverlayView*)view {
    [self presentAssetsFolderPicker];
}

- (void)prepareForSegue:(UIStoryboardSegue *)segue sender:(id)sender {
    if ([segue.destinationViewController isKindOfClass:[TouchOverlayViewController class]]) {
        TouchOverlayViewController *child = (TouchOverlayViewController*)segue.destinationViewController;
        [child setParentVC:self];
    }
}

@end
