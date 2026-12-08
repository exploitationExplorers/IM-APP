import Foundation

// The harness represents a single command from a native caller and uses only
// test snapshots supplied through stdin. It does not link the chat application.
struct Fixture: Decodable {
    let identity: String
    let state: Data?
    let command: Data?
}

struct Response: Encodable {
    let state: Data
    let reply: Data
    let status: Int32
}

func execute(_ fixture: Fixture) throws -> Response {
    let identity = Data(fixture.identity.utf8)
    let state = fixture.state ?? Data()
    let command = fixture.command ?? Data()
    var output = IME2EEResult()
    defer { im_e2ee_result_clear(&output) }
    let status = identity.withUnsafeBytes { identityBytes in
        state.withUnsafeBytes { stateBytes in
            command.withUnsafeBytes { commandBytes in
                im_e2ee_execute(
                    identityBytes.bindMemory(to: UInt8.self).baseAddress, identityBytes.count,
                    stateBytes.bindMemory(to: UInt8.self).baseAddress, stateBytes.count,
                    commandBytes.bindMemory(to: UInt8.self).baseAddress, commandBytes.count,
                    &output
                )
            }
        }
    }
    func copy(_ buffer: IME2EEBuffer) -> Data {
        guard let bytes = buffer.data, buffer.len > 0 else { return Data() }
        return Data(bytes: bytes, count: buffer.len)
    }
    return Response(state: copy(output.state), reply: copy(output.reply), status: status)
}

let input = FileHandle.standardInput.readDataToEndOfFile()
let fixture = try JSONDecoder().decode(Fixture.self, from: input)
let response = try execute(fixture)
try FileHandle.standardOutput.write(contentsOf: JSONEncoder().encode(response))
