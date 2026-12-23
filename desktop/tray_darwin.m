//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <stdlib.h>

extern void tamumuxTrayAction(int actionID);

@interface TamuMuxTrayDelegate : NSObject
- (void)onAction:(id)sender;
@end

@implementation TamuMuxTrayDelegate
- (void)onAction:(id)sender {
    if ([sender isKindOfClass:[NSMenuItem class]]) {
        NSInteger tag = [(NSMenuItem *)sender tag];
        tamumuxTrayAction((int)tag);
    }
}
@end

static NSStatusItem *gStatusItem = nil;
static TamuMuxTrayDelegate *gTrayDelegate = nil;

void tamumuxTrayShowOrUpdate(const char *titleUTF8, const char *linesJoinedUTF8) {
    NSString *title = titleUTF8 ? [NSString stringWithUTF8String:titleUTF8] : @"TMX";
    NSString *joined = linesJoinedUTF8 ? [NSString stringWithUTF8String:linesJoinedUTF8] : @"";
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gTrayDelegate == nil) {
            gTrayDelegate = [[TamuMuxTrayDelegate alloc] init];
        }
        if (gStatusItem == nil) {
            gStatusItem = [[[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength] retain];
            if (gStatusItem.button != nil) {
                gStatusItem.button.font = [NSFont monospacedDigitSystemFontOfSize:12.0 weight:NSFontWeightMedium];
            }
        }
        if (gStatusItem.button != nil) {
            gStatusItem.button.title = title;
            gStatusItem.button.toolTip = @"TamuMux local TAMU gateway";
        }
        NSMenu *menu = [[NSMenu alloc] initWithTitle:@"TamuMux"];
        if ([joined length] > 0) {
            NSArray<NSString *> *parts = [joined componentsSeparatedByString:@"\n"];
            for (NSString *line in parts) {
                if ([line length] == 0) continue;
                NSMenuItem *info = [[NSMenuItem alloc] initWithTitle:line action:nil keyEquivalent:@""];
                [info setEnabled:NO];
                [menu addItem:info];
                [info release];
            }
            [menu addItem:[NSMenuItem separatorItem]];
        }

        struct { NSString *label; NSInteger tag; } actions[] = {
            { @"Open TamuMux Window", 1 },
            { @"Refresh Usage Now", 2 },
            { @"Copy OpenAI Endpoint URL", 3 },
            { @"Copy Anthropic Endpoint URL", 4 },
            { @"Quit Window (keep service running)", 5 }
        };
        for (int i = 0; i < 5; i++) {
            if (i == 4) {
                [menu addItem:[NSMenuItem separatorItem]];
            }
            NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:actions[i].label action:@selector(onAction:) keyEquivalent:@""];
            [item setTarget:gTrayDelegate];
            [item setTag:actions[i].tag];
            [menu addItem:item];
            [item release];
        }

        [gStatusItem setMenu:menu];
        [menu release];
    });
}

void tamumuxTrayHide(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gStatusItem != nil) {
            [[NSStatusBar systemStatusBar] removeStatusItem:gStatusItem];
            [gStatusItem release];
            gStatusItem = nil;
        }
    });
}
