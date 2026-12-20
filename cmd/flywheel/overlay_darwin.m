// The overlay's window: a borderless panel above everything, full-screen
// apps included, that never takes focus or clicks.

#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#import <QuartzCore/QuartzCore.h>

enum { maxCells = 8 };

// The look is forj's Anvil theme: a rounded slab of obsidian with the
// forge's light along its top edge, steel-white figures, muted labels.
static NSColor *rgb(unsigned c, CGFloat alpha) {
	return [NSColor colorWithSRGBRed:(c >> 16 & 0xff) / 255.0
	                           green:(c >> 8 & 0xff) / 255.0
	                            blue:(c & 0xff) / 255.0
	                           alpha:alpha];
}
enum {
	themeText = 0xe4ecf1,   // --text
	themeMuted = 0x8195a4,  // --muted
	themeBorder = 0x22303b, // --border
	themeSlab = 0x04070a,   // --glass-bg, at .86
	themeLip = 0xffbe6a,    // the top of --glass-edge, at .5
};

// SparkView draws a cell's graph: a line through its readings, oldest left.
@interface SparkView : NSView
@property(nonatomic) NSData *readings; // doubles
@property(nonatomic) NSData *floors;   // doubles: where each zone starts, lowest first
@property(nonatomic) NSData *shades;   // unsigned 0xRRGGBB, one per zone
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
	NSColor *colour = self.colour ?: rgb(themeText, 1);
	NSUInteger zones = MIN(self.floors.length / sizeof(double), self.shades.length / sizeof(unsigned));
	if (zones > 0) {
		// Each zone the graph's scale passes through, as a band behind the
		// line, which then goes in the text colour to stand out on any.
		const double *floor = self.floors.bytes;
		const unsigned *shade = self.shades.bytes;
		for (NSUInteger k = 0; k < zones; k++) {
			double from = MAX(floor[k], lo), to = k + 1 < zones ? MIN(floor[k + 1], hi) : hi;
			if (to <= from) continue;
			[rgb(shade[k], 0.42) setFill];
			NSRectFillUsingOperation(
				NSMakeRect(0, inset + h * (from - lo) / (hi - lo), NSWidth(self.bounds), h * (to - from) / (hi - lo)),
				NSCompositingOperationSourceOver);
		}
		colour = rgb(themeText, 1);
	} else {
		// A wash of the colour under the line, down to the bottom.
		NSBezierPath *area = [path copy];
		[area lineToPoint:NSMakePoint(inset + w, 0)];
		[area lineToPoint:NSMakePoint(inset, 0)];
		[area closePath];
		[[colour colorWithAlphaComponent:0.22] setFill];
		[area fill];
	}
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
static NSColor *dimColour, *textColour;
static CALayer *lip;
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
	// The lit top edge. Layers of an unflipped view count up from the bottom.
	lip.frame = CGRectMake(0, h - MAX(1, scale), w, MAX(1, scale));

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

// The global keys: ctrl-option with an arrow or space, numbered as
// overlayKey in overlay.go expects them.
extern void overlayHotKey(int key);

static OSStatus hotKeyPressed(EventHandlerCallRef next, EventRef event, void *data) {
	EventHotKeyID key;
	if (GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, NULL, sizeof(key), NULL, &key) == noErr) {
		overlayHotKey((int)key.id);
	}
	return noErr;
}

static void registerHotKeys(void) {
	EventTypeSpec pressed = {kEventClassKeyboard, kEventHotKeyPressed};
	InstallEventHandler(GetApplicationEventTarget(), NewEventHandlerUPP(hotKeyPressed), 1, &pressed, NULL, NULL);
	const UInt32 codes[] = {kVK_UpArrow, kVK_DownArrow, kVK_RightArrow, kVK_LeftArrow, kVK_Space};
	for (UInt32 i = 0; i < sizeof(codes) / sizeof(codes[0]); i++) {
		EventHotKeyID key = {'flyw', i + 1};
		EventHotKeyRef ref;
		// A key another app holds just isn't ours; the rest still work.
		RegisterEventHotKey(codes[i], controlKey | optionKey, key, GetApplicationEventTarget(), 0, &ref);
	}
}

// overlayRun shows the panel and runs the app; it doesn't return. corner is
// 0-3: top-left, top-right, bottom-left, bottom-right. screen counts from 1,
// and 0 is the one with the keyboard focus. With keys, it
// takes the global keys too.
void overlayRun(int cells, int corner, int screen, double scale, int keys) {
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
		content.layer.backgroundColor = rgb(themeSlab, 0.86).CGColor;
		content.layer.borderColor = rgb(themeBorder, 1).CGColor;
		content.layer.borderWidth = 1;
		content.layer.cornerRadius = 12 * scale;
		content.layer.masksToBounds = YES; // the lit edge follows the corners
		lip = [CALayer layer];
		lip.backgroundColor = rgb(themeLip, 0.5).CGColor;
		[content.layer addSublayer:lip];

		// forj's readout face if it's installed, else the system's.
		NSFont *valueFont = [NSFont fontWithName:@"JetBrainsMono-SemiBold" size:23 * scale]
			?: [NSFont monospacedDigitSystemFontOfSize:26 * scale weight:NSFontWeightSemibold];
		NSFont *labelFont = [NSFont fontWithName:@"JetBrainsMono-Medium" size:9.5 * scale]
			?: [NSFont systemFontOfSize:10 * scale weight:NSFontWeightMedium];
		NSColor *dim = dimColour = rgb(themeMuted, 1);
		textColour = rgb(themeText, 1);
		for (int i = 0; i < maxCells; i++) {
			values[i] = text(content, valueFont, textColour);
			labels[i] = text(content, labelFont, dim);
			graphs[i] = [[SparkView alloc] initWithFrame:NSZeroRect];
			graphs[i].stroke = 1.5 * scale;
			[content addSubview:graphs[i]];
		}
		noteField = text(content, [NSFont systemFontOfSize:15 * scale weight:NSFontWeightMedium], dim);
		noteField.hidden = YES;
		layout(cells);
		if (keys) registerHotKeys();

		[panel orderFrontRegardless];
		[app run];
	}
}

// overlayCount, overlaySet, overlayBands, overlayGraph and overlayNote may
// be called from any thread.

// overlayCount changes how many figures the panel holds.
void overlayCount(int cells) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (panel && cells != cellCount) layout(cells);
	});
}

// overlaySet gives cell i its label and value. tint is 0xRRGGBB for the
// value, or 0 for the plain text colour.
void overlaySet(int i, const char *label, const char *value, unsigned tint) {
	NSString *l = @(label), *v = @(value);
	dispatch_async(dispatch_get_main_queue(), ^{
		if (i < 0 || i >= cellCount || !values[i]) return;
		labels[i].stringValue = l;
		values[i].stringValue = v;
		values[i].textColor = tint ? rgb(tint, 1) : textColour;
	});
}

// overlayBands gives cell i's graph its zones, copying the n floors and
// colours, or with none takes them away.
void overlayBands(int i, const double *floors, const unsigned *colours, int n) {
	NSData *f = n > 0 ? [NSData dataWithBytes:floors length:n * sizeof(double)] : nil;
	NSData *c = n > 0 ? [NSData dataWithBytes:colours length:n * sizeof(unsigned)] : nil;
	dispatch_async(dispatch_get_main_queue(), ^{
		if (i < 0 || i >= cellCount || !graphs[i]) return;
		graphs[i].floors = f;
		graphs[i].shades = c;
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
		NSColor *c = colour ? rgb(colour, 1) : nil;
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
