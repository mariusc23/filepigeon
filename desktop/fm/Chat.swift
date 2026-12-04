import Foundation
import FoundationModels

let modelID = "apple-on-device"

private let defaultResponseTokens = 512

private let tokenMargin = 64

struct Chat {
    let model = SystemLanguageModel.default

    func handle(_ request: Request) async -> Response {
        switch (request.method, request.path) {
        case ("GET", "/v1/models"):
            if let unavailable = availabilityError() { return unavailable }
            return .json(200, ["object": "list", "data": [["id": modelID, "object": "model", "owned_by": "apple"]]])
        case ("POST", "/v1/chat/completions"):
            do {
                return try await complete(request.body)
            } catch let e as RequestError {
                return .error(e.status, code: e.code, e.message)
            } catch let e as SchemaError {
                return .error(400, code: "invalid_request_error", e.message)
            } catch {
                return errorResponse(error)
            }
        case (_, "/v1/models"), (_, "/v1/chat/completions"):
            return .error(405, code: "invalid_request_error", "\(request.method) is not allowed on \(request.path)")
        default:
            return .error(404, code: "not_found", "no route for \(request.path)")
        }
    }

    func availabilityError() -> Response? {
        guard case .unavailable(let reason) = model.availability else { return nil }
        let message = switch reason {
        case .deviceNotEligible:
            "Apple Intelligence is not available on this Mac"
        case .appleIntelligenceNotEnabled:
            "Apple Intelligence is off; turn it on in System Settings > Apple Intelligence & Siri"
        case .modelNotReady:
            "the Apple Intelligence model is not ready yet; it may still be downloading"
        @unknown default:
            "the Apple Intelligence model is not available"
        }
        return .error(503, code: "model_unavailable", message)
    }

    private func complete(_ body: Data) async throws -> Response {
        guard let req = try? JSONSerialization.jsonObject(with: body) as? [String: Any] else {
            throw RequestError(status: 400, message: "the body is not a JSON object")
        }
        if req["stream"] as? Bool == true {
            throw RequestError(status: 400, message: "streaming is not supported")
        }
        if let unavailable = availabilityError() { return unavailable }

        let (instructions, prompt) = try conversation(req["messages"])
        var schema: GenerationSchema?
        if let format = req["response_format"] as? [String: Any], format["type"] as? String == "json_schema" {
            guard let spec = format["json_schema"] as? [String: Any], let json = spec["schema"] as? [String: Any] else {
                throw RequestError(status: 400, message: "response_format.json_schema.schema is missing")
            }
            schema = try SchemaConverter.convert(json, name: spec["name"] as? String ?? "response")
        }
        let maxTokens = (req["max_completion_tokens"] ?? req["max_tokens"]) as? Int
        if let maxTokens, !(1...model.contextSize).contains(maxTokens) {
            throw RequestError(status: 400, message: "max_tokens must be from 1 to the context size of \(model.contextSize)")
        }
        let fitted = try await fit(instructions: instructions, prompt: prompt, schema: schema, responseTokens: maxTokens ?? defaultResponseTokens)

        var options = GenerationOptions(maximumResponseTokens: maxTokens)
        if let t = req["temperature"] as? Double {
            if t == 0 {
                options.samplingMode = .greedy
            } else {
                options.temperature = t
            }
        }
        let session = LanguageModelSession(model: model, instructions: instructions.isEmpty ? nil : instructions)
        let content: String
        if let schema {
            content = try await session.respond(to: fitted, schema: schema, includeSchemaInPrompt: true, options: options).content.jsonString
        } else {
            content = try await session.respond(to: fitted, options: options).content
        }
        return .json(200, [
            "id": "chatcmpl-\(UUID().uuidString.lowercased())",
            "object": "chat.completion",
            "created": Int(Date().timeIntervalSince1970),
            "model": modelID,
            "choices": [[
                "index": 0,
                "message": ["role": "assistant", "content": content],
                "finish_reason": "stop",
            ]],
        ])
    }

    private func conversation(_ value: Any?) throws -> (instructions: String, prompt: String) {
        guard let messages = value as? [[String: Any]], !messages.isEmpty else {
            throw RequestError(status: 400, message: "messages must be a non-empty array")
        }
        var system: [String] = []
        var turns: [(role: String, text: String)] = []
        for m in messages {
            let role = m["role"] as? String ?? "user"
            let text = try messageText(m["content"])
            if role == "system" || role == "developer" {
                system.append(text)
            } else {
                turns.append((role, text))
            }
        }
        guard !turns.isEmpty else {
            throw RequestError(status: 400, message: "messages has no user message")
        }
        if turns.count == 1 {
            return (system.joined(separator: "\n\n"), turns[0].text)
        }
        let prompt = turns.map { "\($0.role): \($0.text)" }.joined(separator: "\n\n")
        return (system.joined(separator: "\n\n"), prompt)
    }

    private func messageText(_ content: Any?) throws -> String {
        if let s = content as? String { return s }
        guard let parts = content as? [[String: Any]] else {
            throw RequestError(status: 400, message: "message content must be a string or an array of parts")
        }
        return try parts.map { part in
            guard part["type"] as? String == "text", let text = part["text"] as? String else {
                throw RequestError(status: 400, message: "only text content parts are supported")
            }
            return text
        }.joined(separator: "\n")
    }

    /// filepigeon puts the text of the file in the last <content> element.
    /// Only that text can be shorter without a change to the task, so fit
    /// cuts it until the request fits the context window.
    private func fit(instructions: String, prompt: String, schema: GenerationSchema?, responseTokens: Int) async throws -> String {
        let budget = model.contextSize - responseTokens - tokenMargin
        var fixed = 0
        if !instructions.isEmpty {
            fixed += try await model.tokenCount(for: Instructions(instructions))
        }
        if let schema {
            fixed += try await model.tokenCount(for: schema)
        }
        var prompt = prompt
        for _ in 0..<4 {
            let used = try await fixed + model.tokenCount(for: prompt)
            if used <= budget { return prompt }
            guard let range = contentRange(in: prompt), !range.isEmpty else { break }
            let content = String(prompt[range])
            let contentTokens = max(try await model.tokenCount(for: content), 1)
            let keepTokens = contentTokens - (used - budget)
            let keep = keepTokens <= 0 ? 0 : Int(Double(content.count) * Double(keepTokens) / Double(contentTokens) * 0.9)
            prompt.replaceSubrange(range, with: content.prefix(keep))
        }
        let used = try await fixed + model.tokenCount(for: prompt)
        if used <= budget { return prompt }
        throw RequestError(
            status: 413,
            message: "the prompt needs \(used + responseTokens) tokens, more than the context size of \(model.contextSize)",
            code: "context_length_exceeded")
    }

    private func contentRange(in prompt: String) -> Range<String.Index>? {
        guard let open = prompt.range(of: "<content>", options: .backwards),
              let close = prompt.range(of: "</content>", range: open.upperBound..<prompt.endIndex)
        else { return nil }
        return open.upperBound..<close.lowerBound
    }

    private func errorResponse(_ error: Error) -> Response {
        if #available(macOS 27.0, *), let e = error as? LanguageModelError {
            switch e {
            case .contextSizeExceeded(let c):
                return .error(413, code: "context_length_exceeded", "the prompt needs \(c.tokenCount) tokens, more than the context size of \(c.contextSize)")
            case .rateLimited(let r):
                return rateLimited(until: r.resetDate)
            case .guardrailViolation:
                return .error(400, code: "guardrail_violation", "the Apple Intelligence guardrails blocked this content")
            case .refusal:
                return .error(400, code: "refusal", "the model refused to answer")
            case .unsupportedLanguageOrLocale:
                return .error(400, code: "unsupported_language", "the model does not support the language of this content")
            case .timeout:
                return .error(504, code: "timeout", "the model did not answer in time")
            default:
                return .error(400, code: "invalid_request_error", e.localizedDescription)
            }
        }
        if let e = error as? LanguageModelSession.GenerationError {
            switch e {
            case .exceededContextWindowSize:
                return .error(413, code: "context_length_exceeded", "the prompt is larger than the context size of \(model.contextSize)")
            case .rateLimited, .concurrentRequests:
                return rateLimited(until: nil)
            case .guardrailViolation:
                return .error(400, code: "guardrail_violation", "the Apple Intelligence guardrails blocked this content")
            case .refusal:
                return .error(400, code: "refusal", "the model refused to answer")
            case .unsupportedLanguageOrLocale:
                return .error(400, code: "unsupported_language", "the model does not support the language of this content")
            case .unsupportedGuide, .decodingFailure:
                return .error(400, code: "invalid_request_error", e.localizedDescription)
            case .assetsUnavailable:
                return .error(503, code: "model_unavailable", "the Apple Intelligence model is not available: \(e.localizedDescription)")
            @unknown default:
                return .error(500, code: "server_error", e.localizedDescription)
            }
        }
        return .error(500, code: "server_error", error.localizedDescription)
    }

    private func rateLimited(until reset: Date?) -> Response {
        let seconds = max(1, Int((reset?.timeIntervalSinceNow ?? 30).rounded(.up)))
        return .error(429, code: "rate_limited", "the model is busy; try again in \(seconds)s", headers: ["Retry-After": String(seconds)])
    }
}
