import Foundation
import Network

struct Request {
    let method: String
    let path: String
    let headers: [String: String]
    let body: Data
}

struct Response {
    var status: Int
    var headers: [String: String] = [:]
    var body: Data

    static func json(_ status: Int, _ object: Any, headers: [String: String] = [:]) -> Response {
        let data = (try? JSONSerialization.data(withJSONObject: object, options: [.sortedKeys])) ?? Data("{}".utf8)
        return Response(status: status, headers: headers.merging(["Content-Type": "application/json"]) { a, _ in a }, body: data)
    }

    static func error(_ status: Int, code: String, _ message: String, headers: [String: String] = [:]) -> Response {
        json(status, ["error": ["message": message, "type": code, "code": code]], headers: headers)
    }
}

private let maxRequestSize = 16 << 20

final class HTTPServer: Sendable {
    private let listener: NWListener
    private let queue = DispatchQueue(label: "filepigeon-fm.http")
    private let handler: @Sendable (Request) async -> Response

    init(host: String, port: UInt16, handler: @escaping @Sendable (Request) async -> Response) throws {
        guard let nwPort = NWEndpoint.Port(rawValue: port) else {
            throw POSIXError(.EINVAL)
        }
        let params = NWParameters.tcp
        params.requiredLocalEndpoint = .hostPort(host: NWEndpoint.Host(host), port: nwPort)
        listener = try NWListener(using: params)
        self.handler = handler
    }

    func start(onFailure: @escaping @Sendable (Error) -> Void, onReady: @escaping @Sendable () -> Void) {
        listener.stateUpdateHandler = { state in
            switch state {
            case .ready: onReady()
            case .failed(let error): onFailure(error)
            default: break
            }
        }
        listener.newConnectionHandler = { [self] conn in
            conn.start(queue: queue)
            Task { await self.serve(conn) }
        }
        listener.start(queue: queue)
    }

    private func serve(_ conn: NWConnection) async {
        defer { conn.cancel() }
        let response: Response
        do {
            guard let request = try await read(conn) else { return }
            response = await handler(request)
        } catch let e as RequestError {
            response = .error(e.status, code: e.code, e.message)
        } catch {
            return
        }
        await write(response, to: conn)
    }

    private func read(_ conn: NWConnection) async throws -> Request? {
        var buffer = Data()
        let separator = Data("\r\n\r\n".utf8)
        var headerEnd: Range<Data.Index>?
        while headerEnd == nil {
            guard let chunk = try await receive(conn) else { return nil }
            buffer.append(chunk)
            headerEnd = buffer.range(of: separator)
            if headerEnd == nil && buffer.count > 64 << 10 {
                throw RequestError(status: 431, message: "request headers are too large")
            }
        }
        let head = String(decoding: buffer[..<headerEnd!.lowerBound], as: UTF8.self)
        var lines = head.components(separatedBy: "\r\n")
        let requestLine = lines.removeFirst().split(separator: " ")
        guard requestLine.count >= 2 else {
            throw RequestError(status: 400, message: "malformed request line")
        }
        var headers: [String: String] = [:]
        for line in lines {
            guard let colon = line.firstIndex(of: ":") else { continue }
            let name = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            headers[name] = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
        }
        if headers["transfer-encoding"] != nil {
            throw RequestError(status: 411, message: "send the body with Content-Length")
        }
        let length = Int(headers["content-length"] ?? "0") ?? -1
        guard length >= 0, length <= maxRequestSize else {
            throw RequestError(status: 413, message: "the request body is too large")
        }
        var body = Data(buffer[headerEnd!.upperBound...])
        while body.count < length {
            guard let chunk = try await receive(conn) else { return nil }
            body.append(chunk)
        }
        return Request(
            method: String(requestLine[0]),
            path: String(requestLine[1].split(separator: "?", maxSplits: 1)[0]),
            headers: headers,
            body: body.prefix(length))
    }

    private func receive(_ conn: NWConnection) async throws -> Data? {
        try await withCheckedThrowingContinuation { cont in
            conn.receive(minimumIncompleteLength: 1, maximumLength: 64 << 10) { data, _, isComplete, error in
                if let error {
                    cont.resume(throwing: error)
                } else if let data, !data.isEmpty {
                    cont.resume(returning: data)
                } else {
                    cont.resume(returning: isComplete ? nil : Data())
                }
            }
        }
    }

    private func write(_ response: Response, to conn: NWConnection) async {
        var head = "HTTP/1.1 \(response.status) \(reason(response.status))\r\n"
        var headers = response.headers
        headers["Content-Length"] = String(response.body.count)
        headers["Connection"] = "close"
        for (name, value) in headers.sorted(by: { $0.key < $1.key }) {
            head += "\(name): \(value)\r\n"
        }
        head += "\r\n"
        var data = Data(head.utf8)
        data.append(response.body)
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            conn.send(content: data, completion: .contentProcessed { _ in cont.resume() })
        }
    }
}

struct RequestError: Error {
    let status: Int
    let message: String
    var code = "invalid_request_error"
}

private func reason(_ status: Int) -> String {
    switch status {
    case 200: "OK"
    case 400: "Bad Request"
    case 404: "Not Found"
    case 405: "Method Not Allowed"
    case 411: "Length Required"
    case 413: "Payload Too Large"
    case 429: "Too Many Requests"
    case 431: "Request Header Fields Too Large"
    case 500: "Internal Server Error"
    case 503: "Service Unavailable"
    case 504: "Gateway Timeout"
    default: "Status"
    }
}
