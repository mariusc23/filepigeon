import Foundation
import FoundationModels

let usage = """
    usage: filepigeon-fm [--host 127.0.0.1] [--port 11535] [--exit-with-stdin]

    Serves Apple's on-device Foundation Models as an OpenAI-compatible API:
    GET /v1/models and POST /v1/chat/completions.

    --exit-with-stdin  stop when standard input closes, so the helper stops
                       when the process that started it stops
    """

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data("filepigeon-fm: \(message)\n".utf8))
    exit(1)
}

var host = "127.0.0.1"
var port: UInt16 = 11535
var exitWithStdin = false
var args = CommandLine.arguments.dropFirst()
while let arg = args.popFirst() {
    switch arg {
    case "--host":
        guard let v = args.popFirst() else { fail("--host needs a value") }
        host = v
    case "--port":
        guard let v = args.popFirst(), let p = UInt16(v) else { fail("--port needs a number") }
        port = p
    case "--exit-with-stdin":
        exitWithStdin = true
    case "-h", "--help":
        print(usage)
        exit(0)
    default:
        fail("unknown argument \(arg)\n\(usage)")
    }
}

let chat = Chat()
let address = "\(host):\(port)"
let server: HTTPServer
do {
    server = try HTTPServer(host: host, port: port) { await chat.handle($0) }
} catch {
    fail("listen on \(address): \(error)")
}
server.start(
    onFailure: { fail("listen on \(address): \($0)") },
    onReady: {
        let status = chat.availabilityError() == nil ? "available" : "not available"
        FileHandle.standardError.write(Data("filepigeon-fm: listening on \(address), model \(status), context size \(chat.model.contextSize)\n".utf8))
    })

if exitWithStdin {
    Thread.detachNewThread {
        while !FileHandle.standardInput.availableData.isEmpty {}
        exit(0)
    }
}
dispatchMain()
