// The overlay's window: a borderless panel above everything, full-screen
// apps included, that never takes focus or clicks.

#import <Cocoa/Cocoa.h>

enum { maxCells = 8 };

static NSTextField *values[maxCells], *labels[maxCells];
static NSTextField *noteField;
static int cellCount;

static NSTextField *text(NSView *parent, NSRect frame, NSFont *font, NSColor *color) {
	NSTextField *f = [NSTextField labelWithString:@""];
	f.frame = frame;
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

// overlayRun shows the panel and runs the app; it doesn't return. corner is
// 0-3: top-left, top-right, bottom-left, bottom-right. screen counts from 1,
// and 0 is the one with the keyboard focus.
void overlayRun(int cells, int corner, int screen, double scale) {
	@autoreleasepool {
		NSApplication *app = [NSApplication sharedApplication];
		// No Dock icon or menu bar, and it may join another app's
		// full-screen space.
		[app setActivationPolicy:NSApplicationActivationPolicyAccessory];

		cellCount = MIN(cells, maxCells);
		CGFloat cellW = 106 * scale, pad = 10 * scale;
		CGFloat valueH = 32 * scale, labelH = 13 * scale;
		CGFloat w = cellCount * cellW + 2 * pad, h = valueH + labelH + 2 * pad;

		NSScreen *scr = NSScreen.mainScreen;
		if (screen >= 1 && screen <= (int)NSScreen.screens.count) {
			scr = NSScreen.screens[screen - 1];
		}
		// The top comes from visibleFrame so it clears the menu bar and
		// the notch; the bottom from frame, as the Dock is gone when a
		// video is full screen.
		NSRect full = scr.frame, vis = scr.visibleFrame;
		CGFloat margin = 12 * scale;
		CGFloat x = (corner & 1) ? NSMaxX(full) - w - margin : NSMinX(full) + margin;
		CGFloat y = (corner & 2) ? NSMinY(full) + margin : NSMaxY(vis) - h - margin;

		NSPanel *panel = [[NSPanel alloc]
			initWithContentRect:NSMakeRect(x, y, w, h)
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
		NSColor *dim = [NSColor colorWithWhite:1 alpha:0.6];
		for (int i = 0; i < cellCount; i++) {
			CGFloat cx = pad + i * cellW;
			values[i] = text(content, NSMakeRect(cx, pad + labelH, cellW, valueH), valueFont, NSColor.whiteColor);
			labels[i] = text(content, NSMakeRect(cx, pad, cellW, labelH), labelFont, dim);
		}
		NSFont *noteFont = [NSFont systemFontOfSize:15 * scale weight:NSFontWeightMedium];
		CGFloat noteH = 20 * scale;
		noteField = text(content, NSMakeRect(pad, (h - noteH) / 2, w - 2 * pad, noteH), noteFont, dim);
		noteField.hidden = YES;

		[panel orderFrontRegardless];
		[app run];
	}
}

// overlaySet and overlayNote may be called from any thread.

void overlaySet(int i, const char *label, const char *value) {
	NSString *l = @(label), *v = @(value);
	dispatch_async(dispatch_get_main_queue(), ^{
		if (i < 0 || i >= cellCount || !values[i]) return;
		labels[i].stringValue = l;
		values[i].stringValue = v;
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
		for (int i = 0; i < cellCount; i++) {
			values[i].hidden = show;
			labels[i].hidden = show;
		}
	});
}
