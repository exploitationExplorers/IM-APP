#import <Foundation/Foundation.h>
#import <OpenIMSDK/OpenIMSDK.h>
#import <MJExtension/MJExtension.h>
#import "NativeOpenIMBridge.h"
@import OpenIMCore;

static void Check(BOOL condition, NSString *reason) {
    if (!condition) {
        NSLog(@"FAIL: %@", reason);
        exit(1);
    }
}

int main(void) {
    @autoreleasepool {
        // Legacy Outbox payload: MJExtension previously included this computed property.
        NSDictionary *legacy = @{@"clientMsgID": @"mention-regression", @"contentType": @106,
            @"atTextElem": @{@"text": @"@member hello", @"atUserList": @[@"member"],
                @"atUsersInfo": @[@{@"atUserID": @"member", @"groupNickname": @"Member"}],
                @"isAtAll": @YES, @"isAtSelf": @NO}};
        @try {
            NativeOpenIMBridge *bridge = [NativeOpenIMBridge new];
            NSString *directory = [NSTemporaryDirectory() stringByAppendingPathComponent:NSUUID.UUID.UUIDString];
            NSError *directoryError;
            Check([NSFileManager.defaultManager createDirectoryAtPath:directory withIntermediateDirectories:YES attributes:nil error:&directoryError], @"create isolated SDK directory");
            Check([bridge initializeAPI:@"http://127.0.0.1:1" ws:@"ws://127.0.0.1:1" directory:directory events:^(NSString *name, NSDictionary *payload) {}], @"initialize real SDK without login");
            NSDictionary *item = [bridge unpack:[legacy mj_JSONString]];
            Check([item[@"id"] isEqual:legacy[@"clientMsgID"]], @"preserve stable Outbox ID");
            Check([item[@"text"] isEqual:@"@member hello"], @"preserve mention text");
            OIMMessageInfo *restored = [OIMMessageInfo mj_objectWithKeyValues:item[@"serialized"]];
            Check([restored.atTextElem.atUserList isEqual:@[@"member"]], @"preserve mention recipients");
            Check([restored.atTextElem.atUsersInfo.firstObject.groupNickname isEqual:@"Member"], @"preserve mention names");
            Check(!restored.atTextElem.isAtAll, @"derive @all from recipients, not legacy flag");
            NSDictionary *serialized = [item[@"serialized"] mj_JSONObject];
            Check(!serialized[@"atTextElem"][@"isAtAll"] && !serialized[@"atTextElem"][@"isAtSelf"], @"omit computed fields on serialization");

            NSDictionary *nested = @{@"clientMsgID": @"quote-regression", @"contentType": @114,
                @"quoteElem": @{@"text": @"reply", @"quoteMessage": legacy}};
            NSDictionary *quote = [bridge unpack:[nested mj_JSONString]];
            OIMMessageInfo *quoted = [OIMMessageInfo mj_objectWithKeyValues:quote[@"serialized"]];
            Check([quoted.quoteElem.quoteMessage.clientMsgID isEqual:legacy[@"clientMsgID"]], @"restore nested legacy mention");
            Check([quoted.quoteElem.quoteMessage.atTextElem.atUserList isEqual:@[@"member"]], @"preserve nested recipients");

            NSString *allTag = Open_im_sdkGetAtAllTag(@"serialization-regression");
            OIMAtTextElem *all = [OIMAtTextElem new];
            all.atUserList = @[allTag];
            OIMAtTextElem *allRestored = [OIMAtTextElem mj_objectWithKeyValues:all.mj_JSONString];
            Check(allRestored.isAtAll, @"preserve @all semantics after round trip");
            Check([bridge shutdown], @"shut down isolated SDK");
            NSLog(@"PASS: legacy Outbox, nested quotes, recipients and @all round trip");
        } @catch (NSException *exception) {
            NSLog(@"FAIL: %@: %@", exception.name, exception.reason);
            return 1;
        }
    }
    return 0;
}
