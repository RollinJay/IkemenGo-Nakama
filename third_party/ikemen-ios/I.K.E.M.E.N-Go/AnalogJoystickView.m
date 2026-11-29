//
//  AnalogJoystickView.m
//  I.K.E.M.E.N-Go
//
//  Created by Jesuszilla on 8/24/26.
//

#import "AnalogJoystickView.h"

#import <Foundation/Foundation.h>

@interface AnalogJoystickView()

@property (nonatomic, strong) UIView *baseView;
@property (nonatomic, strong) UIView *handleView;
@property (nonatomic, assign, readonly) CGFloat maxRadius;

@end

IB_DESIGNABLE
@implementation AnalogJoystickView

- (instancetype)initWithFrame:(CGRect)frame {
    self = [super initWithFrame:frame];
    if (self) {
        [self setupViews];
    }
    return self;
}

- (instancetype)initWithCoder:(NSCoder *)coder {
    self = [super initWithCoder:coder];
    if (self) {
        [self setupViews];
    }
    return self;
}

// As the Android app's JoystickOverlay: the base is a third of the view
// across from its centre, and the handle travels as far; the whole view
// takes the touch.
- (CGFloat)maxRadius {
    CGFloat minDimension = fmin(self.bounds.size.width, self.bounds.size.height);
    return minDimension / 3.0;
}

- (void)setupViews {
    if (_baseView) {
        return;
    }
    self.multipleTouchEnabled = NO;
    
    // Base outer circle, white at 0x44 as the Android app's
    _baseView = [[UIView alloc] init];
    _baseView.backgroundColor = [[UIColor whiteColor] colorWithAlphaComponent:0x44 / 255.0];
    _baseView.userInteractionEnabled = NO;
    [self addSubview:_baseView];
    
    // Center handle, white at 0x88
    _handleView = [[UIView alloc] init];
    _handleView.backgroundColor = [[UIColor whiteColor] colorWithAlphaComponent:0x88 / 255.0];
    _handleView.userInteractionEnabled = NO;
    [self addSubview:_handleView];
}

- (void)layoutSubviews {
    [super layoutSubviews];
    
    [self setupViews];
    
    // Fallback size for IB canvas if bounds are 0
    CGFloat minDimension = fmin(self.bounds.size.width, self.bounds.size.height);
    if (minDimension <= 0) {
        minDimension = 120.0;
    }
    
    // As the Android app's JoystickOverlay draws it: the base two thirds of
    // the view across, the handle half the base, both centred. The view (in
    // the classic and grid layouts 125 across for the left stick, 120 for
    // the right) is the stick's reach; a base drawn as big as the view
    // looked half as big again as Android's, and the right one reached up
    // under the attack buttons.
    CGPoint centre = CGPointMake(minDimension / 2.0, minDimension / 2.0);
    if (self.bounds.size.width > 0 && self.bounds.size.height > 0) {
        centre = CGPointMake(CGRectGetMidX(self.bounds), CGRectGetMidY(self.bounds));
    }
    CGFloat baseSize = minDimension * 2.0 / 3.0;
    self.baseView.bounds = CGRectMake(0, 0, baseSize, baseSize);
    self.baseView.center = centre;
    self.baseView.layer.cornerRadius = baseSize / 2.0;
    self.baseView.clipsToBounds = YES;
    
    CGFloat handleSize = baseSize / 2.0;
    self.handleView.bounds = CGRectMake(0, 0, handleSize, handleSize);
    self.handleView.layer.cornerRadius = handleSize / 2.0;
    self.handleView.center = centre;
    self.handleView.clipsToBounds = YES;
    
    [self bringSubviewToFront:self.handleView];
}

#pragma mark - Touch Event Handling

- (void)touchesBegan:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    UITouch *touch = [touches anyObject];
    if (touch) {
        [self updateHandleForTouchPoint:[touch locationInView:self]];
    }
}

- (void)touchesMoved:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    UITouch *touch = [touches anyObject];
    if (touch) {
        [self updateHandleForTouchPoint:[touch locationInView:self]];
    }
}

- (void)touchesEnded:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self resetHandle];
}

- (void)touchesCancelled:(NSSet<UITouch *> *)touches withEvent:(UIEvent *)event {
    [self resetHandle];
}

#pragma mark - Stick Logic

- (void)updateHandleForTouchPoint:(CGPoint)touchPoint {
    CGPoint center = CGPointMake(CGRectGetMidX(self.bounds), CGRectGetMidY(self.bounds));
    CGFloat dx = touchPoint.x - center.x;
    CGFloat dy = touchPoint.y - center.y;
    CGFloat distance = hypotf(dx, dy);
    
    CGFloat clampRadius = self.maxRadius; // the base's edge, as on Android
    
    if (distance <= clampRadius) {
        self.handleView.center = touchPoint;
    } else {
        // Clamp position
        CGFloat angle = atan2f(dy, dx);
        CGFloat clampedX = center.x + cosf(angle) * clampRadius;
        CGFloat clampedY = center.y + sinf(angle) * clampRadius;
        self.handleView.center = CGPointMake(clampedX, clampedY);
    }
    
    // Calculate normalized [-1.0,1.0] coordinates
    CGFloat normX = (self.handleView.center.x - center.x) / clampRadius;
    CGFloat normY = (self.handleView.center.y - center.y) / clampRadius;
    
    if ([self.delegate respondsToSelector:@selector(joystick:didMoveX:y:)]) {
        // Invert Y to match standard joystick direction
        [self.delegate joystick:self didMoveX:normX y:-normY];
    }
}

- (void)resetHandle {
    CGPoint center = CGPointMake(CGRectGetMidX(self.bounds), CGRectGetMidY(self.bounds));
    
    [UIView animateWithDuration:0.1 animations:^{
        self.handleView.center = center;
    }];
    
    if ([self.delegate respondsToSelector:@selector(joystick:didMoveX:y:)]) {
        [self.delegate joystick:self didMoveX:0.0 y:0.0];
    }
}
@end
