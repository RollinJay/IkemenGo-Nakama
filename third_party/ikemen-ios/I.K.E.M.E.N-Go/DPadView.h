//
//  DPadView.h
//  I.K.E.M.E.N-Go
//
//  Created by Jesuszilla on 8/25/26.
//

#import <UIKit/UIKit.h>

typedef NS_OPTIONS(NSUInteger, DPadDirection) {
    DPadDirectionNeutral = 0,
    DPadDirectionUp      = 1 << 0,
    DPadDirectionDown    = 1 << 1,
    DPadDirectionLeft    = 1 << 2,
    DPadDirectionRight   = 1 << 3,
};

@class DPadView;

@protocol DPadDelegate <NSObject>
// Used to implement DPad emulation
- (void)dPad:(DPadView *)dPad didChangeDirection:(DPadDirection)direction;
@end

IB_DESIGNABLE
@interface DPadView : UIView

@property (nonatomic, weak) IBOutlet id<DPadDelegate> delegate;

@property (nonatomic, assign) IBInspectable CGFloat deadZone;

// Offset in pt. of the roll (default 6.0pt.); the disc is no longer drawn
// rolling, as the Android app's d-pad does not move.
@property (nonatomic, assign) IBInspectable CGFloat maxDiscOffset;

// The game's glyph for each direction (the engine writes up.png, down.png,
// left.png and right.png beside the buttons' glyphs), nil for none: drawn
// where the Android app's d-pad has its arrow buttons, each a third of the
// d-pad across by its edge, the glyph a fifth of the way in, at half opacity.
- (void)setGlyphUp:(UIImage *)up down:(UIImage *)down left:(UIImage *)left right:(UIImage *)right;

@end
