//go:build desktop && darwin

#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#include "_cgo_export.h"

void fpSetInAppSwitcher(int on) {
	[NSApp setActivationPolicy:on ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
}

static NSArray<NSURL *> *fileURLs(NSPasteboard *pb) {
	return [pb readObjectsForClasses:@[ [NSURL class] ] options:@{NSPasteboardURLReadingFileURLsOnlyKey : @YES}];
}

static BOOL sendFiles(NSPasteboard *pb) {
	NSMutableArray<NSString *> *paths = [NSMutableArray array];
	for (NSURL *u in fileURLs(pb)) {
		[paths addObject:u.path];
	}
	if (paths.count == 0) {
		return NO;
	}
	char **list = malloc(paths.count * sizeof(char *));
	for (NSUInteger i = 0; i < paths.count; i++) {
		list[i] = (char *)paths[i].fileSystemRepresentation;
	}
	fpOrganize(list, (int)paths.count);
	free(list);
	return YES;
}

static NSDragOperation dropEntered(NSButton *self, SEL _cmd, id<NSDraggingInfo> info) {
	if (fileURLs(info.draggingPasteboard).count == 0) {
		return NSDragOperationNone;
	}
	self.highlighted = YES;
	return NSDragOperationCopy;
}

static void dropExited(NSButton *self, SEL _cmd, id<NSDraggingInfo> info) {
	self.highlighted = NO;
}

static BOOL dropPerform(NSButton *self, SEL _cmd, id<NSDraggingInfo> info) {
	self.highlighted = NO;
	return sendFiles(info.draggingPasteboard);
}

// AppKit can use a private subclass for the status item button, so the drop
// target subclasses the class that the button has, not NSStatusBarButton.
static Class dropClass(Class base) {
	NSString *name = [@"FPDrop_" stringByAppendingString:NSStringFromClass(base)];
	Class c = NSClassFromString(name);
	if (c != nil) {
		return c;
	}
	c = objc_allocateClassPair(base, name.UTF8String, 0);
	class_addMethod(c, @selector(draggingEntered:), (IMP)dropEntered, "Q@:@");
	class_addMethod(c, @selector(draggingUpdated:), (IMP)dropEntered, "Q@:@");
	class_addMethod(c, @selector(draggingExited:), (IMP)dropExited, "v@:@");
	class_addMethod(c, @selector(performDragOperation:), (IMP)dropPerform, "B@:@");
	objc_registerClassPair(c);
	return c;
}

static NSButton *statusButton(NSView *v) {
	if ([v isKindOfClass:[NSStatusBarButton class]]) {
		return (NSButton *)v;
	}
	for (NSView *sub in v.subviews) {
		NSButton *b = statusButton(sub);
		if (b != nil) {
			return b;
		}
	}
	return nil;
}

int fpEnableTrayDrop(void) {
	int n = 0;
	for (NSWindow *w in NSApp.windows) {
		NSButton *b = statusButton(w.contentView);
		if (b == nil) {
			continue;
		}
		if (![NSStringFromClass(b.class) hasPrefix:@"FPDrop_"]) {
			object_setClass(b, dropClass(b.class));
		}
		[b registerForDraggedTypes:@[ NSPasteboardTypeFileURL ]];
		n++;
	}
	return n;
}

@interface FPServices : NSObject
@end

@implementation FPServices
- (void)organizeFiles:(NSPasteboard *)pb userData:(NSString *)data error:(NSString **)error {
	if (!sendFiles(pb)) {
		*error = @"There are no files to organize.";
	}
}
@end

static FPServices *services;

void fpRegisterServices(void) {
	services = [FPServices new];
	NSApp.servicesProvider = services;
	NSUpdateDynamicServices();
}
