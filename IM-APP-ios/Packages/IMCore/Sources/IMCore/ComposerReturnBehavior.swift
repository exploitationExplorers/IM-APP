public enum ComposerReturnBehavior: Equatable {
    case send
    case insertNewline

    public static func action(enterToSend: Bool) -> ComposerReturnBehavior {
        enterToSend ? .send : .insertNewline
    }
}
