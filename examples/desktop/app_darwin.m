// The Cocoa side of the browser: a window with a toolbar (back, forward,
// reload, address bar) above a view that shows the frames panda paints and
// sends it the mouse and keyboard input. Everything else happens in Go.

#import <Cocoa/Cocoa.h>

// Implemented in Go (main_darwin.go). They return at once.
extern void goNavigate(char *input);
extern void goBack(void);
extern void goForward(void);
extern void goReload(void);
extern void goResize(double width, double height, double scale);
extern void goMouseMove(double x, double y, int buttons);
extern void goMouseButton(int down, double x, double y, int button, int clicks, unsigned long flags);
extern void goScroll(double x, double y, double dx, double dy);
extern void goKey(int down, int keyCode, char *chars, unsigned long flags);
extern void goPaste(char *text);

// PandaPageView shows the page and forwards its input. Its coordinates are
// flipped, like the page's: y grows downwards from the top left.
@interface PandaPageView : NSView
@property(strong) NSImage *frameImage;
@property(strong) NSCursor *pageCursor;
- (void)reportSize;
- (void)showCursor:(NSCursor *)cursor;
@end

@interface PandaApp : NSObject <NSApplicationDelegate, NSTextFieldDelegate>
@property(strong) NSWindow *window;
@property(strong) NSTextField *address;
@property(strong) NSButton *backButton;
@property(strong) NSButton *forwardButton;
@property(strong) NSButton *reloadButton;
@property(strong) NSProgressIndicator *spinner;
@property(strong) PandaPageView *page;
@property(copy) NSString *url;
- (void)buildWindowWithWidth:(CGFloat)width height:(CGFloat)height;
- (void)showURL:(NSString *)url title:(NSString *)title back:(BOOL)back forward:(BOOL)forward loading:(BOOL)loading;
@end

static PandaApp *gApp;

@implementation PandaPageView {
    NSTrackingArea *_tracking;
}

- (BOOL)isFlipped {
    return YES;
}

- (BOOL)acceptsFirstResponder {
    return YES;
}

- (BOOL)acceptsFirstMouse:(NSEvent *)event {
    return YES;
}

- (void)drawRect:(NSRect)dirty {
    [[NSColor whiteColor] setFill];
    NSRectFill(dirty);
    NSImage *image = self.frameImage;
    if (image != nil) {
        [image drawInRect:NSMakeRect(0, 0, image.size.width, image.size.height)
                 fromRect:NSZeroRect
                operation:NSCompositingOperationSourceOver
                 fraction:1
           respectFlipped:YES
                    hints:nil];
    }
}

#pragma mark - Size

- (void)reportSize {
    CGFloat scale = self.window != nil ? self.window.backingScaleFactor : 2;
    goResize(self.bounds.size.width, self.bounds.size.height, scale);
}

- (void)setFrameSize:(NSSize)size {
    [super setFrameSize:size];
    [self reportSize];
}

- (void)viewDidChangeBackingProperties {
    [super viewDidChangeBackingProperties];
    [self reportSize];
}

#pragma mark - Mouse

- (void)updateTrackingAreas {
    if (_tracking != nil) {
        [self removeTrackingArea:_tracking];
    }
    _tracking = [[NSTrackingArea alloc]
        initWithRect:NSZeroRect
             options:NSTrackingMouseMoved | NSTrackingCursorUpdate | NSTrackingActiveInKeyWindow | NSTrackingInVisibleRect
               owner:self
            userInfo:nil];
    [self addTrackingArea:_tracking];
    [super updateTrackingAreas];
}

- (void)cursorUpdate:(NSEvent *)event {
    [(self.pageCursor ?: NSCursor.arrowCursor) set];
}

- (void)showCursor:(NSCursor *)cursor {
    self.pageCursor = cursor;
    NSPoint p = [self convertPoint:self.window.mouseLocationOutsideOfEventStream fromView:nil];
    if (NSPointInRect(p, self.bounds)) {
        [cursor set];
    }
}

- (void)moveWithEvent:(NSEvent *)event {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    // Bit 0 left, 1 right, 2 middle: the same as MouseEvent.buttons.
    goMouseMove(p.x, p.y, (int)NSEvent.pressedMouseButtons);
}

- (void)buttonWithEvent:(NSEvent *)event down:(int)down {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    int button = 0;
    switch (event.type) {
    case NSEventTypeRightMouseDown:
    case NSEventTypeRightMouseUp:
        button = 2;
        break;
    case NSEventTypeOtherMouseDown:
    case NSEventTypeOtherMouseUp:
        button = 1;
        break;
    default:
        break;
    }
    goMouseButton(down, p.x, p.y, button, (int)event.clickCount, (unsigned long)event.modifierFlags);
}

- (void)mouseMoved:(NSEvent *)event {
    [self moveWithEvent:event];
}

- (void)mouseDragged:(NSEvent *)event {
    [self moveWithEvent:event];
}

- (void)rightMouseDragged:(NSEvent *)event {
    [self moveWithEvent:event];
}

- (void)otherMouseDragged:(NSEvent *)event {
    [self moveWithEvent:event];
}

- (void)mouseDown:(NSEvent *)event {
    [self.window makeFirstResponder:self];
    [self buttonWithEvent:event down:1];
}

- (void)mouseUp:(NSEvent *)event {
    [self buttonWithEvent:event down:0];
}

- (void)rightMouseDown:(NSEvent *)event {
    [self buttonWithEvent:event down:1];
}

- (void)rightMouseUp:(NSEvent *)event {
    [self buttonWithEvent:event down:0];
}

- (void)otherMouseDown:(NSEvent *)event {
    [self buttonWithEvent:event down:1];
}

- (void)otherMouseUp:(NSEvent *)event {
    [self buttonWithEvent:event down:0];
}

- (void)scrollWheel:(NSEvent *)event {
    NSPoint p = [self convertPoint:event.locationInWindow fromView:nil];
    CGFloat dx = -event.scrollingDeltaX, dy = -event.scrollingDeltaY;
    if (!event.hasPreciseScrollingDeltas) {
        // A mouse wheel scrolls by lines.
        dx *= 40;
        dy *= 40;
    }
    goScroll(p.x, p.y, dx, dy);
}

#pragma mark - Keyboard

- (void)keyWithEvent:(NSEvent *)event down:(int)down {
    NSString *chars = event.characters ?: @"";
    goKey(down, event.keyCode, (char *)chars.UTF8String, (unsigned long)event.modifierFlags);
}

- (void)keyDown:(NSEvent *)event {
    [self keyWithEvent:event down:1];
}

- (void)keyUp:(NSEvent *)event {
    [self keyWithEvent:event down:0];
}

// Edit > Paste (Cmd+V) types the clipboard's text into the focused field.
- (void)paste:(id)sender {
    NSString *text = [NSPasteboard.generalPasteboard stringForType:NSPasteboardTypeString];
    if (text.length > 0) {
        goPaste((char *)text.UTF8String);
    }
}

@end

static NSButton *ToolbarButton(NSString *symbol, NSString *label, SEL action, id target) {
    NSImage *image = [NSImage imageWithSystemSymbolName:symbol accessibilityDescription:label];
    NSButton *button = [NSButton buttonWithImage:image target:target action:action];
    button.bordered = NO;
    button.toolTip = label;
    return button;
}

@implementation PandaApp

- (void)buildWindowWithWidth:(CGFloat)width height:(CGFloat)height {
    NSWindow *window = [[NSWindow alloc]
        initWithContentRect:NSMakeRect(0, 0, width, height)
                  styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable
                    backing:NSBackingStoreBuffered
                      defer:NO];
    window.releasedWhenClosed = NO;
    window.title = @"panda";
    window.contentMinSize = NSMakeSize(480, 320);

    // The toolbar sits in the title bar, below the title.
    CGFloat bar = 36;
    NSView *toolbar = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, width, bar)];

    self.backButton = ToolbarButton(@"chevron.left", @"Back", @selector(back:), self);
    self.forwardButton = ToolbarButton(@"chevron.right", @"Forward", @selector(forward:), self);
    self.reloadButton = ToolbarButton(@"arrow.clockwise", @"Reload", @selector(reload:), self);
    NSArray<NSButton *> *buttons = @[ self.backButton, self.forwardButton, self.reloadButton ];
    for (NSUInteger i = 0; i < buttons.count; i++) {
        buttons[i].frame = NSMakeRect(8 + 30 * i, 4, 28, 28);
        buttons[i].autoresizingMask = NSViewMaxXMargin;
        [toolbar addSubview:buttons[i]];
    }
    self.backButton.enabled = NO;
    self.forwardButton.enabled = NO;

    NSTextField *address = [NSTextField textFieldWithString:@""];
    address.frame = NSMakeRect(104, 6, width - 104 - 36, 24);
    address.autoresizingMask = NSViewWidthSizable;
    address.bezelStyle = NSTextFieldRoundedBezel;
    address.placeholderString = @"Search or enter address";
    address.cell.scrollable = YES;
    address.cell.wraps = NO;
    address.delegate = self;
    [toolbar addSubview:address];
    self.address = address;

    NSProgressIndicator *spinner = [[NSProgressIndicator alloc] initWithFrame:NSMakeRect(width - 26, 10, 16, 16)];
    spinner.style = NSProgressIndicatorStyleSpinning;
    spinner.controlSize = NSControlSizeSmall;
    spinner.displayedWhenStopped = NO;
    spinner.autoresizingMask = NSViewMinXMargin;
    [toolbar addSubview:spinner];
    self.spinner = spinner;

    NSTitlebarAccessoryViewController *accessory = [NSTitlebarAccessoryViewController new];
    accessory.view = toolbar;
    accessory.layoutAttribute = NSLayoutAttributeBottom;
    [window addTitlebarAccessoryViewController:accessory];

    self.page = [[PandaPageView alloc] initWithFrame:NSMakeRect(0, 0, width, height)];
    window.contentView = self.page;
    self.window = window;
}

- (void)showURL:(NSString *)url title:(NSString *)title back:(BOOL)back forward:(BOOL)forward loading:(BOOL)loading {
    self.url = url;
    // Don't overwrite what is being typed.
    if (self.address.currentEditor == nil) {
        self.address.stringValue = url;
    }
    self.window.title = title.length > 0 ? title : (url.length > 0 ? url : @"panda");
    self.backButton.enabled = back;
    self.forwardButton.enabled = forward;
    if (loading) {
        [self.spinner startAnimation:nil];
    } else {
        [self.spinner stopAnimation:nil];
    }
}

- (void)back:(id)sender {
    goBack();
}

- (void)forward:(id)sender {
    goForward();
}

- (void)reload:(id)sender {
    goReload();
}

- (void)openLocation:(id)sender {
    [self.window makeFirstResponder:self.address];
}

- (BOOL)validateMenuItem:(NSMenuItem *)item {
    if (item.action == @selector(back:)) {
        return self.backButton.enabled;
    }
    if (item.action == @selector(forward:)) {
        return self.forwardButton.enabled;
    }
    return YES;
}

// Return in the address bar opens the page; Escape restores the URL.
- (BOOL)control:(NSControl *)control textView:(NSTextView *)textView doCommandBySelector:(SEL)command {
    if (command == @selector(insertNewline:)) {
        goNavigate((char *)self.address.stringValue.UTF8String);
        [self.window makeFirstResponder:self.page];
        return YES;
    }
    if (command == @selector(cancelOperation:)) {
        self.address.stringValue = self.url ?: @"";
        [self.window makeFirstResponder:self.page];
        return YES;
    }
    return NO;
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)sender {
    return YES;
}

@end

static NSMenuItem *MenuItem(NSString *title, SEL action, NSString *key, id target) {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title action:action keyEquivalent:key];
    item.target = target;
    return item;
}

static void BuildMenu(PandaApp *app) {
    NSString *name = NSProcessInfo.processInfo.processName;

    NSMenu *appMenu = [[NSMenu alloc] initWithTitle:name];
    [appMenu addItem:MenuItem([@"Hide " stringByAppendingString:name], @selector(hide:), @"h", nil)];
    [appMenu addItem:[NSMenuItem separatorItem]];
    [appMenu addItem:MenuItem([@"Quit " stringByAppendingString:name], @selector(terminate:), @"q", nil)];

    NSMenu *fileMenu = [[NSMenu alloc] initWithTitle:@"File"];
    [fileMenu addItem:MenuItem(@"Open Location…", @selector(openLocation:), @"l", app)];
    [fileMenu addItem:MenuItem(@"Close Window", @selector(performClose:), @"w", nil)];

    // Without an Edit menu, Cmd+C/V/X/A don't work in the address bar.
    NSMenu *editMenu = [[NSMenu alloc] initWithTitle:@"Edit"];
    [editMenu addItem:MenuItem(@"Undo", @selector(undo:), @"z", nil)];
    [editMenu addItem:MenuItem(@"Redo", @selector(redo:), @"Z", nil)];
    [editMenu addItem:[NSMenuItem separatorItem]];
    [editMenu addItem:MenuItem(@"Cut", @selector(cut:), @"x", nil)];
    [editMenu addItem:MenuItem(@"Copy", @selector(copy:), @"c", nil)];
    [editMenu addItem:MenuItem(@"Paste", @selector(paste:), @"v", nil)];
    [editMenu addItem:MenuItem(@"Select All", @selector(selectAll:), @"a", nil)];

    NSMenu *viewMenu = [[NSMenu alloc] initWithTitle:@"View"];
    [viewMenu addItem:MenuItem(@"Reload Page", @selector(reload:), @"r", app)];

    NSMenu *historyMenu = [[NSMenu alloc] initWithTitle:@"History"];
    [historyMenu addItem:MenuItem(@"Back", @selector(back:), @"[", app)];
    [historyMenu addItem:MenuItem(@"Forward", @selector(forward:), @"]", app)];

    NSMenu *windowMenu = [[NSMenu alloc] initWithTitle:@"Window"];
    [windowMenu addItem:MenuItem(@"Minimize", @selector(performMiniaturize:), @"m", nil)];

    NSMenu *menubar = [NSMenu new];
    for (NSMenu *menu in @[ appMenu, fileMenu, editMenu, viewMenu, historyMenu, windowMenu ]) {
        NSMenuItem *item = [NSMenuItem new];
        item.submenu = menu;
        [menubar addItem:item];
    }
    NSApp.mainMenu = menubar;
    NSApp.windowsMenu = windowMenu;
}

#pragma mark - Called from Go

void appRun(int width, int height, int focusAddress) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        [NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];

        gApp = [PandaApp new];
        NSApp.delegate = gApp;
        BuildMenu(gApp);
        [gApp buildWindowWithWidth:width height:height];

        [gApp.window center];
        [gApp.window makeKeyAndOrderFront:nil];
        [gApp.page reportSize];
        if (focusAddress) {
            [gApp.window makeFirstResponder:gApp.address];
        } else {
            [gApp.window makeFirstResponder:gApp.page];
        }
        [NSApp activateIgnoringOtherApps:YES];

        [NSApp run];
    }
}

// appShowFrame shows RGBA pixels (premultiplied, as Go's image.RGBA). It is
// called from a Go goroutine and copies the pixels before it returns.
void appShowFrame(const void *pixels, int width, int height, int stride, double scale) {
    CFDataRef data = CFDataCreate(NULL, pixels, (CFIndex)stride * height);
    CGDataProviderRef provider = CGDataProviderCreateWithCFData(data);
    CGColorSpaceRef space = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGImageRef image = CGImageCreate(width, height, 8, 32, stride, space,
                                     (CGBitmapInfo)kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big,
                                     provider, NULL, false, kCGRenderingIntentDefault);
    CGColorSpaceRelease(space);
    CGDataProviderRelease(provider);
    CFRelease(data);
    if (image == NULL) {
        return;
    }

    NSSize size = NSMakeSize(width / scale, height / scale);
    dispatch_async(dispatch_get_main_queue(), ^{
        gApp.page.frameImage = [[NSImage alloc] initWithCGImage:image size:size];
        CGImageRelease(image);
        gApp.page.needsDisplay = YES;
    });
}

void appShowLocation(const char *url, const char *title, int back, int forward, int loading) {
    @autoreleasepool {
        NSString *u = [[NSString alloc] initWithUTF8String:url] ?: @"";
        NSString *t = [[NSString alloc] initWithUTF8String:title] ?: @"";
        dispatch_async(dispatch_get_main_queue(), ^{
            [gApp showURL:u title:t back:back != 0 forward:forward != 0 loading:loading != 0];
        });
    }
}

void appShowCursor(const char *cursor) {
    @autoreleasepool {
        NSString *name = [[NSString alloc] initWithUTF8String:cursor] ?: @"";
        dispatch_async(dispatch_get_main_queue(), ^{
            NSCursor *c = NSCursor.arrowCursor;
            if ([name isEqualToString:@"pointer"]) {
                c = NSCursor.pointingHandCursor;
            } else if ([name isEqualToString:@"text"]) {
                c = NSCursor.IBeamCursor;
            } else if ([name isEqualToString:@"crosshair"]) {
                c = NSCursor.crosshairCursor;
            } else if ([name isEqualToString:@"not-allowed"]) {
                c = NSCursor.operationNotAllowedCursor;
            } else if ([name isEqualToString:@"grab"]) {
                c = NSCursor.openHandCursor;
            } else if ([name isEqualToString:@"grabbing"]) {
                c = NSCursor.closedHandCursor;
            }
            [gApp.page showCursor:c];
        });
    }
}
