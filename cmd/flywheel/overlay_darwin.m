// The overlay's window: a borderless panel above everything, full-screen
// apps included, that never takes focus or clicks.

#import <Cocoa/Cocoa.h>

enum { maxCells = 8 };

// SparkView draws a cell's graph: a line through its readings, oldest left.
@interface SparkView : NSView
@property(nonatomic) NSData *readings; // doubles
@property(nonatomic) double span;      // the least the height stands for
@property(nonatomic) CGFloat stroke;
@property(nonatomic) NSColor *colour;
@end

@implementation SparkView
- (void)drawRect:(NSRect)dirty {
	NSUInteger n = self.readings.length / sizeof(double);
	if (n < 2) return;
	const double *v = self.readings.bytes;
	double lo = v[0], hi = v[0];
	for (NSUInteger i = 1; i < n; i++) {
		lo = MIN(lo, v[i]);
		hi = MAX(hi, v[i]);
	}
	if (hi - lo < self.span) {
		// A steady figure is a line through the middle, not noise blown up.
		double mid = (lo + hi) / 2;
		lo = mid - self.span / 2;
		hi = mid + self.span / 2;
	}
	CGFloat inset = self.stroke, w = NSWidth(self.bounds) - 2 * inset, h = NSHeight(self.bounds) - 2 * inset;
	NSBezierPath *path = [NSBezierPath bezierPath];
	for (NSUInteger i = 0; i < n; i++) {
		NSPoint p = NSMakePoint(inset + w * i / (n - 1), inset + h * (v[i] - lo) / (hi - lo));
		if (i == 0) [path moveToPoint:p]; else [path lineToPoint:p];
	}
	NSColor *colour = self.colour ?: NSColor.whiteColor;
	// A wash of the colour under the line, down to the bottom.
	NSBezierPath *area = [path copy];
	[area lineToPoint:NSMakePoint(inset + w, 0)];
	[area lineToPoint:NSMakePoint(inset, 0)];
	[area closePath];
	[[colour colorWithAlphaComponent:0.22] setFill];
	[area fill];
	path.lineWidth = self.stroke;
	path.lineJoinStyle = NSLineJoinStyleRound;
	[colour setStroke];
	[path stroke];
}
@end

static NSPanel *panel;
static NSTextField *values[maxCells], *labels[maxCells];
static SparkView *graphs[maxCells];
static NSTextField *noteField;
static NSColor *dimColour;
static int cellCount;
static int panelCorner;
static double panelScale;
static NSRect screenFull, screenVisible;

static NSTextField *text(NSView *parent, NSFont *font, NSColor *color) {
	NSTextField *f = [NSTextField labelWithString:@""];
	f.font = font;
	f.textColor = color;
	f.alignment = NSTextAlignmentCenter;
	f.lineBreakMode = NSLineBreakByClipping;
	[parent addSubview:f];
	return f;
}

int overlayScreens(void) {
	return (int)NSScreen.screens.count;
}

// layout sizes the panel for n cells and keeps it in its corner.
static void layout(int n) {
	cellCount = MAX(1, MIN(n, maxCells));
	CGFloat scale = panelScale;
	CGFloat cellW = 106 * scale, pad = 10 * scale;
	CGFloat valueH = 32 * scale, labelH = 13 * scale;
	CGFloat graphH = 22 * scale, gap = 5 * scale;
	CGFloat w = cellCount * cellW + 2 * pad, h = valueH + labelH + gap + graphH + 2 * pad;

	// The top comes from the visible frame so it clears the menu bar and
	// the notch; the bottom from the full one, as the Dock is gone when a
	// video is full screen.
	CGFloat margin = 12 * scale;
	CGFloat x = (panelCorner & 1) ? NSMaxX(screenFull) - w - margin : NSMinX(screenFull) + margin;
	CGFloat y = (panelCorner & 2) ? NSMinY(screenFull) + margin : NSMaxY(screenVisible) - h - margin;
	[panel setFrame:NSMakeRect(x, y, w, h) display:YES];

	BOOL note = !noteField.hidden;
	for (int i = 0; i < maxCells; i++) {
		CGFloat cx = pad + i * cellW;
		// A figure without a graph sits in the middle of the panel's height.
		CGFloat base = graphs[i].readings ? pad + graphH + gap : (h - valueH - labelH) / 2;
		values[i].frame = NSMakeRect(cx, base + labelH, cellW, valueH);
		labels[i].frame = NSMakeRect(cx, base, cellW, labelH);
		graphs[i].frame = NSMakeRect(cx + 10 * scale, pad, cellW - 20 * scale, graphH);
		values[i].hidden = labels[i].hidden = graphs[i].hidden = note || i >= cellCount;
	}
	CGFloat noteH = 20 * scale;
	noteField.frame = NSMakeRect(pad, (h - noteH) / 2, w - 2 * pad, noteH);
}

// overlayRun shows the panel and runs the app; it doesn't return. corner is
// 0-3: top-left, top-right, bottom-left, bottom-right. screen counts from 1,
// and 0 is the one with the keyboard focus.
void overlayRun(int cells, int corner, int screen, double scale) {
	@autoreleasepool {
		NSApplication *app = [NSApplication sharedApplication];
		// No Dock icon or menu bar, and it may join another app's
		// full-screen space.
		[app setActivationPolicy:NSApplicationActivationPolicyAccessory];

		NSScreen *scr = NSScreen.mainScreen;
		if (screen >= 1 && screen <= (int)NSScreen.screens.count) {
			scr = NSScreen.screens[screen - 1];
		}
		screenFull = scr.frame;
		screenVisible = scr.visibleFrame;
		panelCorner = corner;
		panelScale = scale;

		panel = [[NSPanel alloc]
			initWithContentRect:NSMakeRect(0, 0, 100, 100)
			          styleMask:NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel
			            backing:NSBackingStoreBuffered
			              defer:NO];
		panel.level = NSScreenSaverWindowLevel;
		panel.collectionBehavior = NSWindowCollectionBehaviorCanJoinAllSpaces |
			NSWindowCollectionBehaviorFullScreenAuxiliary |
			NSWindowCollectionBehaviorStationary |
			NSWindowCollectionBehaviorIgnoresCycle;
		panel.opaque = NO;
		panel.backgroundColor = NSColor.clearColor;
		panel.hasShadow = NO;
		panel.ignoresMouseEvents = YES;
		panel.hidesOnDeactivate = NO;
		panel.floatingPanel = YES;

		NSView *content = panel.contentView;
		content.wantsLayer = YES;
		content.layer.backgroundColor = [NSColor colorWithWhite:0 alpha:0.75].CGColor;
		content.layer.cornerRadius = 12 * scale;

		NSFont *valueFont = [NSFont monospacedDigitSystemFontOfSize:26 * scale weight:NSFontWeightSemibold];
		NSFont *labelFont = [NSFont systemFontOfSize:10 * scale weight:NSFontWeightMedium];
		NSColor *dim = dimColour = [NSColor colorWithWhite:1 alpha:0.6];
		for (int i = 0; i < maxCells; i++) {
			values[i] = text(content, valueFont, NSColor.whiteColor);
			labels[i] = text(content, labelFont, dim);
			graphs[i] = [[SparkView alloc] initWithFrame:NSZeroRect];
			graphs[i].stroke = 1.5 * scale;
			[content addSubview:graphs[i]];
		}
		noteField = text(content, [NSFont systemFontOfSize:15 * scale weight:NSFontWeightMedium], dim);
		noteField.hidden = YES;
		layout(cells);

		[panel orderFrontRegardless];
		[app run];
	}
}

// overlayCount, overlaySet, overlayGraph and overlayNote may be called from
// any thread.

// overlayCount changes how many figures the panel holds.
void overlayCount(int cells) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (panel && cells != cellCount) layout(cells);
	});
}

void overlaySet(int i, const char *label, const char *value) {
	NSString *l = @(label), *v = @(value);
	dispatch_async(dispatch_get_main_queue(), ^{
		if (i < 0 || i >= cellCount || !values[i]) return;
		labels[i].stringValue = l;
		values[i].stringValue = v;
	});
}

// overlayGraph gives cell i its graph, copying the n readings, or with none
// takes it away. colour is 0xRRGGBB for the graph and the cell's label, or 0
// for a cell that has neither.
void overlayGraph(int i, const double *readings, int n, double span, unsigned colour) {
	NSData *data = n > 0 ? [NSData dataWithBytes:readings length:n * sizeof(double)] : nil;
	dispatch_async(dispatch_get_main_queue(), ^{
		if (i < 0 || i >= cellCount || !graphs[i]) return;
		BOOL moved = (data == nil) != (graphs[i].readings == nil);
		graphs[i].readings = data;
		graphs[i].span = span;
		NSColor *c = colour ? [NSColor colorWithSRGBRed:(colour >> 16 & 0xff) / 255.0
		                                          green:(colour >> 8 & 0xff) / 255.0
		                                           blue:(colour & 0xff) / 255.0
		                                          alpha:1] : nil;
		graphs[i].colour = c;
		labels[i].textColor = c ?: dimColour;
		graphs[i].needsDisplay = YES;
		if (moved) layout(cellCount);
	});
}

// overlayNote replaces the figures with a line of text, or brings them back
// if note is empty.
void overlayNote(const char *note) {
	NSString *n = @(note);
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!noteField) return;
		BOOL show = n.length > 0;
		noteField.stringValue = n;
		noteField.hidden = !show;
		for (int i = 0; i < maxCells; i++) {
			values[i].hidden = labels[i].hidden = graphs[i].hidden = show || i >= cellCount;
		}
	});
}
