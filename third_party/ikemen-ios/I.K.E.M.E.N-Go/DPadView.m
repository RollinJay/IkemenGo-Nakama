//
//  DPadView.m
//  I.K.E.M.E.N-Go
//
//  Created by Jesuszilla on 8/25/26.
//

#import "DPadView.h"

@interface DPadView()

@property (nonatomic, assign) DPadDirection currentDirection;
@property (nonatomic, assign) CGPoint discOffset;
@property (nonatomic, strong) UIImage *glyphUp;
@property (nonatomic, strong) UIImage *glyphDown;
@property (nonatomic, strong) UIImage *glyphLeft;
@property (nonatomic, strong) UIImage *glyphRight;

@end

IB_DESIGNABLE
@implementation DPadView

- (instancetype)initWithCoder:(NSCoder *)coder {
    self = [super initWithCoder:coder];
    if (self) {
        [self commonInit];
    }
    return self;
}

- (instancetype)initWithFrame:(CGRect)frame {
    self = [super initWithFrame:frame];
    if (self) {
        [self commonInit];
    }
    return self;
}

- (BOOL)pointInside:(CGPoint)point withEvent:(UIEvent *)event {
    return [super pointInside:point withEvent:event];
}


- (void)setDeadZone:(CGFloat)deadZone {
    _deadZone = deadZone;
    [self setNeedsDisplay];
}

- (void)setMaxDiscOffset:(CGFloat)maxDiscOffset {
    _maxDiscOffset = maxDiscOffset;
    [self setNeedsDisplay];
}

- (void)commonInit {
    self.multipleTouchEnabled = NO;
    self.opaque = NO;
    self.backgroundColor = [UIColor clearColor];
    // Set preview defaults if not already set
    if (_deadZone <= 0) {
        _deadZone = 0.20;
    }
    if (_maxDiscOffset <= 0) {
        _maxDiscOffset = 6.0;
    }
    _discOffset = CGPointZero;
    _currentDirection = DPadDirectionNeutral;
}

// Drawn as the Android app's d-pad (virtual_controller.xml's dpad_container):
// its round_button tinted #88FFFFFF, which makes both the disc and its rim
// white at 0x88 of 0x88 (27%), the rim 2 across at the d-pad's 150 (scaling
// with it) and drawn over the disc's edge; then the four arrows, where its
// arrow buttons are, each a third of the d-pad across by its edge. Nothing
// moves while pressed, as on Android. The game's direction glyphs, or
// without them the arrow buttons' black arrows, at half opacity.
- (void)drawRect:(CGRect)rect {
    [super drawRect:rect];
    
    CGContextRef ctx = UIGraphicsGetCurrentContext();
    if (!ctx) {
        return;
    }
    
    // Fallback bounds
    CGFloat width = self.bounds.size.width > 0 ? self.bounds.size.width : 120.0;
    CGFloat height = self.bounds.size.height > 0 ? self.bounds.size.height : 120.0;
    CGFloat size = MIN(width, height);
    CGPoint center = CGPointMake(width / 2.0, height / 2.0);
    
    CGFloat alpha = (0x88 / 255.0) * (0x88 / 255.0);
    CGFloat rim = 2.0 * size / 150.0;
    CGFloat r = size / 2.0 - rim / 2.0;
    CGRect discRect = CGRectMake(center.x - r, center.y - r, r * 2.0, r * 2.0);
    CGContextSetRGBFillColor(ctx, 1.0, 1.0, 1.0, alpha);
    CGContextFillEllipseInRect(ctx, discRect);
    CGContextSetRGBStrokeColor(ctx, 1.0, 1.0, 1.0, alpha);
    CGContextSetLineWidth(ctx, rim);
    CGContextStrokeEllipseInRect(ctx, discRect);
    
    CGFloat cell = size / 3.0;
    CGPoint centres[4] = {
        CGPointMake(center.x, center.y - cell), CGPointMake(center.x, center.y + cell),
        CGPointMake(center.x - cell, center.y), CGPointMake(center.x + cell, center.y),
    };
    UIImage *glyphs[4] = {self.glyphUp, self.glyphDown, self.glyphLeft, self.glyphRight};
    NSString *arrows[4] = {@"\u2191", @"\u2193", @"\u2190", @"\u2192"};
    for (int i = 0; i < 4; i++) {
        if (glyphs[i]) {
            [self drawGlyph:glyphs[i] centre:centres[i] cell:cell context:ctx];
        } else {
            [self drawArrow:arrows[i] centre:centres[i] cell:cell];
        }
    }
}

// An arrow button's text, as Android draws it with no glyph: black, at half
// opacity, about a third of the button high.
- (void)drawArrow:(NSString *)arrow centre:(CGPoint)c cell:(CGFloat)cell {
    NSDictionary *attrs = @{
        NSFontAttributeName: [UIFont systemFontOfSize:cell * 0.36],
        NSForegroundColorAttributeName: [UIColor colorWithWhite:0.0 alpha:0.5],
    };
    CGSize textSize = [arrow sizeWithAttributes:attrs];
    [arrow drawAtPoint:CGPointMake(c.x - textSize.width / 2.0, c.y - textSize.height / 2.0) withAttributes:attrs];
}

- (void)setGlyphUp:(UIImage *)up down:(UIImage *)down left:(UIImage *)left right:(UIImage *)right {
    self.glyphUp = up;
    self.glyphDown = down;
    self.glyphLeft = left;
    self.glyphRight = right;
    [self setNeedsDisplay];
}

// image fitted inside a cell across, a fifth of the way in, centred on c, its
// pixels kept sharp as the game draws them (the Android app's GlyphDrawable),
// at half opacity as Android's arrow buttons draw theirs (alpha 0.5 in its
// virtual_controller.xml).
- (void)drawGlyph:(UIImage *)image centre:(CGPoint)c cell:(CGFloat)cell context:(CGContextRef)ctx {
    if (!image || image.size.width <= 0 || image.size.height <= 0) {
        return;
    }
    CGFloat box = cell * 0.6;
    CGFloat scale = MIN(box / image.size.width, box / image.size.height);
    CGFloat w = image.size.width * scale, h = image.size.height * scale;
    CGContextSaveGState(ctx);
    CGContextSetInterpolationQuality(ctx, kCGInterpolationNone);
    [image drawInRect:CGRectMake(c.x - w / 2.0, c.y - h / 2.0, w, h) blendMode:kCGBlendModeNormal alpha:0.5];
    CGContextRestoreGState(ctx);
}

#pragma mark - Touch Behavior
- (void)touchesBegan:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self processTouch:[touches anyObject]];
}

- (void)touchesMoved:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self processTouch:[touches anyObject]];
}

- (void)touchesEnded:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self resetDPad];
}

- (void)touchesCancelled:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self resetDPad];
}

- (void)processTouch:(UITouch *)touch {
    if (!touch) {
        return;
    }
    
    CGPoint point = [touch locationInView:self];
    CGPoint center = CGPointMake(CGRectGetMidX(self.bounds), CGRectGetMidY(self.bounds));
    CGFloat maxRadius = MIN(self.bounds.size.width, self.bounds.size.height) / 2.0;
    
    CGFloat dx = (point.x - center.x) / maxRadius;
    CGFloat dy = (point.y - center.y) / maxRadius;
    CGFloat dist = hypotf(dx, dy);
    
    // Deadzone Evaluation
    if (dist < _deadZone) {
        [self resetDPad];
        return;
    }
    
    // Angle Calculation
    CGFloat rad = atan2f(dy, dx);
    CGFloat deg = rad * (180.0 / M_PI);
    if (deg < 0) {
        deg += 360.0;
    }
    
    // Sector Mapping (wider diagonals version)
    DPadDirection newDir = DPadDirectionNeutral;
    if (deg >= 345 || deg < 15)       newDir = DPadDirectionRight;                     // Right (Narrower)
    else if (deg >= 15 && deg < 75)   newDir = DPadDirectionDown | DPadDirectionRight; // Down-Right (Wider)
    else if (deg >= 75 && deg < 105)  newDir = DPadDirectionDown;                      // Down (Narrower)
    else if (deg >= 105 && deg < 165) newDir = DPadDirectionDown | DPadDirectionLeft;  // Down-Left (Wider)
    else if (deg >= 165 && deg < 195) newDir = DPadDirectionLeft;                      // Left (Narrower)
    else if (deg >= 195 && deg < 255) newDir = DPadDirectionUp | DPadDirectionLeft;    // Up-Left (Wider)
    else if (deg >= 255 && deg < 285) newDir = DPadDirectionUp;                        // Up (Narrower)
    else if (deg >= 285 && deg < 345) newDir = DPadDirectionUp | DPadDirectionRight;   // Up-Right (Wider)
    
    // Sector Mapping (old, equal sectors version)
//    if (deg >= 337.5 || deg < 22.5)       newDir = DPadDirectionRight;
//    else if (deg >= 22.5 && deg < 67.5)   newDir = DPadDirectionDown | DPadDirectionRight;
//    else if (deg >= 67.5 && deg < 112.5)  newDir = DPadDirectionDown;
//    else if (deg >= 112.5 && deg < 157.5) newDir = DPadDirectionDown | DPadDirectionLeft;
//    else if (deg >= 157.5 && deg < 202.5) newDir = DPadDirectionLeft;
//    else if (deg >= 202.5 && deg < 247.5) newDir = DPadDirectionUp | DPadDirectionLeft;
//    else if (deg >= 247.5 && deg < 292.5) newDir = DPadDirectionUp;
//    else if (deg >= 292.5 && deg < 337.5) newDir = DPadDirectionUp | DPadDirectionRight;
    
    // Dynamic Vector Displacement Offset
    CGFloat normDist = MIN(dist, 1.0);
    CGPoint offVector = CGPointMake(cosf(rad)*normDist*_maxDiscOffset,
                                    sinf(rad)*normDist*_maxDiscOffset);
    
    [self updateDirection:newDir offset:offVector];
}

- (void)updateDirection:(DPadDirection)direction offset:(CGPoint)offset {
    // Kept, though nothing draws it: the d-pad stays still, as on Android.
    self.discOffset = offset;
    
    if (self.currentDirection != direction) {
        self.currentDirection = direction;
        
        if ([self.delegate respondsToSelector:@selector(dPad:didChangeDirection:)]) {
            [self.delegate dPad:self didChangeDirection:self.currentDirection];
        }
    }
}

- (void)resetDPad {
    [self updateDirection:DPadDirectionNeutral offset:CGPointZero];
}

@end
