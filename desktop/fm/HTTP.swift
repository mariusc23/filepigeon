import Foundation
import Network
import Synchronization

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
private let maxHeaderSize = 64 << 10
private let maxConnections = 16
private let readTimeout: DispatchTimeInterval = .seconds(30)

final class HTTPServer: Sendable {
    private let listener: NWListener
    private let queue = DispatchQueue(label: "filepigeon-fm.http")
    private let handler: @Sendable (Request) async -> Response
    private let allowedHosts: Set<String>
    private let connections = Mutex(0)

    init(host: String, port: UInt16, handler: @escaping @Sendable (Request) async -> Response) throws {
        guard let nwPort = NWEndpoint.Port(rawValue: port) else {
            throw POSIXError(.EINVAL)
        }
        let params = NWParameters.tcp
        params.requiredLocalEndpoint = .hostPort(host: NWEndpoint.Host(host), port: nwPort)
        listener = try NWListener(using: params)
        self.handler = handler
        let names = ["127.0.0.1", "localhost", "[::1]", host.contains(":") ? "[\(host)]" : host]
        allowedHosts = Set(names.map { "\($0.lowercased()):\(port)" })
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
            let accepted = connections.withLock { count in
                guard count < maxConnections else { return false }
                count += 1
                return true
            }
            Task {
                if accepted {
                    await serve(conn)
                    connections.withLock { $0 -= 1 }
                } else {
                    await write(.error(429, code: "rate_limited", "too many connections; try again in 1s", headers: ["Retry-After": "1"]), to: conn)
                    conn.cancel()
                }
            }
        }
        listener.start(queue: queue)
    }

    private func serve(_ conn: NWConnection) async {
        defer { conn.cancel() }
        let request: Request?
        do {
            request = try await read(conn)
        } catch let e as RequestError {
            await write(.error(e.status, code: e.code, e.message), to: conn)
            return
        } catch {
            return
        }
        guard let request else { return }
        let work = Task { await handler(request) }
        // When the client closes the connection, nobody can read the answer.
        // Thus the model run stops.
        onClose(conn) { work.cancel() }
        let response = await work.value
        if work.isCancelled { return }
        await write(response, to: conn)
    }

    private func read(_ conn: NWConnection) async throws -> Request? {
        let timeout = DispatchWorkItem {
            let response = Response.error(408, code: "invalid_request_error", "the request did not arrive in time")
            conn.send(content: encode(response), completion: .contentProcessed { _ in conn.cancel() })
        }
        queue.asyncAfter(deadline: .now() + readTimeout, execute: timeout)
        defer { timeout.cancel() }
        var buffer = Data()
        let separator = Data("\r\n\r\n".utf8)
        var headerEnd = buffer.range(of: separator)
        while headerEnd == nil {
            guard let chunk = try await receive(conn) else { return nil }
            buffer.append(chunk)
            headerEnd = buffer.range(of: separator)
            if headerEnd == nil && buffer.count > maxHeaderSize {
                throw RequestError(status: 431, message: "request headers are too large")
            }
        }
        guard let headerEnd else { return nil }
        let head = String(decoding: buffer[..<headerEnd.lowerBound], as: UTF8.self)
        var lines = head.components(separatedBy: "\r\n")
        let requestLine = lines.removeFirst().split(separator: " ", omittingEmptySubsequences: false)
        guard requestLine.count == 3, !requestLine[0].isEmpty, requestLine[2].hasPrefix("HTTP/1."),
              let path = requestLine[1].split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false).first,
              path.hasPrefix("/")
        else {
            throw RequestError(status: 400, message: "malformed request line")
        }
        var headers: [String: String] = [:]
        for line in lines {
            guard let colon = line.firstIndex(of: ":") else {
                throw RequestError(status: 400, message: "malformed header line")
            }
            let name = line[..<colon].trimmingCharacters(in: .whitespaces).lowercased()
            let value = line[line.index(after: colon)...].trimmingCharacters(in: .whitespaces)
            if name.isEmpty || (["host", "content-length"].contains(name) && headers[name] != nil && headers[name] != value) {
                throw RequestError(status: 400, message: "malformed header \(name)")
            }
            headers[name] = value
        }
        try checkOrigin(headers)
        if headers["transfer-encoding"] != nil {
            throw RequestError(status: 411, message: "send the body with Content-Length")
        }
        var length = 0
        if let value = headers["content-length"] {
            guard !value.isEmpty, value.allSatisfy({ $0.isASCII && $0.isNumber }), let n = Int(value) else {
                throw RequestError(status: 400, message: "the Content-Length header is not valid")
            }
            length = n
        }
        guard length <= maxRequestSize else {
            throw RequestError(status: 413, message: "the request body is too large")
        }
        let method = String(requestLine[0])
        if method == "POST" {
            let type = headers["content-type"]?.split(separator: ";").first?.trimmingCharacters(in: .whitespaces).lowercased()
            guard type == "application/json" else {
                throw RequestError(status: 415, message: "send the body with Content-Type application/json")
            }
        }
        var body = Data(buffer[headerEnd.upperBound...])
        while body.count < length {
            guard let chunk = try await receive(conn) else { return nil }
            body.append(chunk)
        }
        return Request(method: method, path: String(path), headers: headers, body: body.prefix(length))
    }

    /// A web page can send a POST to this port without CORS approval. The
    /// browser always adds Origin to such a request, and a DNS rebinding
    /// page cannot change the Host. The Go client sends no Origin.
    private func checkOrigin(_ headers: [String: String]) throws {
        if headers["origin"] != nil {
            throw RequestError(status: 403, message: "requests from web pages are not allowed")
        }
        guard let host = headers["host"] else {
            throw RequestError(status: 400, message: "the request has no Host header")
        }
        guard allowedHosts.contains(host.lowercased()) else {
            throw RequestError(status: 403, message: "the Host header \(host) is not this server")
        }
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

    private func onClose(_ conn: NWConnection, _ action: @escaping @Sendable () -> Void) {
        conn.receive(minimumIncompleteLength: 1, maximumLength: 64 << 10) { [self] _, _, isComplete, error in
            if isComplete || error != nil {
                action()
            } else {
                onClose(conn, action)
            }
        }
    }

    private func write(_ response: Response, to conn: NWConnection) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            conn.send(content: encode(response), completion: .contentProcessed { _ in cont.resume() })
        }
    }
}

private func encode(_ response: Response) -> Data {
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
    return data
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
    case 403: "Forbidden"
    case 404: "Not Found"
    case 405: "Method Not Allowed"
    case 408: "Request Timeout"
    case 411: "Length Required"
    case 413: "Payload Too Large"
    case 415: "Unsupported Media Type"
    case 429: "Too Many Requests"
    case 431: "Request Header Fields Too Large"
    case 500: "Internal Server Error"
    case 503: "Service Unavailable"
    case 504: "Gateway Timeout"
    default: "Status"
    }
}
