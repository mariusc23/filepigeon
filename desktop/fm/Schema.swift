import Foundation
import FoundationModels

struct SchemaError: Error {
    let message: String
}

struct SchemaConverter {
    private var dependencies: [DynamicGenerationSchema] = []

    static func convert(_ json: [String: Any], name: String) throws -> GenerationSchema {
        var c = SchemaConverter()
        for key in ["$defs", "definitions"] {
            guard let defs = json[key] as? [String: Any] else { continue }
            for (defName, def) in defs.sorted(by: { $0.key < $1.key }) {
                c.dependencies.append(try c.schema(def, name: defName, named: true))
            }
        }
        let root = try c.schema(json, name: name)
        do {
            return try GenerationSchema(root: root, dependencies: c.dependencies)
        } catch {
            throw SchemaError(message: "the response schema is not supported: \(error.localizedDescription)")
        }
    }

    /// A `$ref` finds a definition by its name, but only objects, enums and
    /// anyOf schemas have a name. With `named`, other kinds get a wrapper
    /// with one choice that has the name.
    private mutating func schema(_ value: Any, name: String, named: Bool = false) throws -> DynamicGenerationSchema {
        guard let s = value as? [String: Any] else {
            throw SchemaError(message: "\(name): a schema must be an object")
        }
        let description = s["description"] as? String
        if let ref = s["$ref"] as? String {
            guard let target = ref.split(separator: "/").last, ref.hasPrefix("#/") else {
                throw SchemaError(message: "\(name): only local $ref values are supported")
            }
            let reference = DynamicGenerationSchema(referenceTo: String(target))
            return named ? DynamicGenerationSchema(name: name, description: description, anyOf: [reference]) : reference
        }
        if let values = s["enum"] as? [Any] {
            let strings = values.compactMap { $0 as? String }
            guard strings.count == values.count, !strings.isEmpty else {
                throw SchemaError(message: "\(name): only string enums are supported")
            }
            return DynamicGenerationSchema(name: name, description: description, anyOf: strings)
        }
        if let constant = s["const"] as? String {
            return DynamicGenerationSchema(name: name, description: description, anyOf: [constant])
        }
        if let choices = (s["anyOf"] ?? s["oneOf"]) as? [Any] {
            let others = choices.filter { !isNull($0) }
            guard !others.isEmpty else {
                throw SchemaError(message: "\(name): anyOf must have a schema besides null")
            }
            var converted: [DynamicGenerationSchema] = []
            for (i, choice) in others.enumerated() {
                converted.append(try schema(choice, name: "\(name)_\(i)"))
            }
            if others.count < choices.count {
                converted.append(.null)
            }
            return DynamicGenerationSchema(name: name, description: description, anyOf: converted)
        }

        var types: [String]
        if let t = s["type"] as? String {
            types = [t]
        } else if let t = s["type"] as? [String] {
            types = t
        } else if s["properties"] != nil {
            types = ["object"]
        } else {
            throw SchemaError(message: "\(name): the schema has no type")
        }
        let nullable = types.contains("null")
        types.removeAll { $0 == "null" }
        guard types.count == 1 else {
            throw SchemaError(message: "\(name): a schema must have one type besides null")
        }
        if nullable {
            let base = try typed(s, type: types[0], name: "\(name)_value", description: description)
            return DynamicGenerationSchema(name: name, description: description, anyOf: [base, .null])
        }
        let base = try typed(s, type: types[0], name: name, description: description)
        guard named, types[0] != "object" else { return base }
        return DynamicGenerationSchema(name: name, description: description, anyOf: [base])
    }

    private mutating func typed(_ s: [String: Any], type: String, name: String, description: String?) throws -> DynamicGenerationSchema {
        switch type {
        case "string":
            var guides: [GenerationGuide<String>] = []
            if let pattern = s["pattern"] as? String {
                guard let regex = try? Regex(pattern) else {
                    throw SchemaError(message: "\(name): the pattern is not a valid regular expression")
                }
                guides.append(.pattern(regex))
            }
            return DynamicGenerationSchema(type: String.self, guides: guides)
        case "integer":
            var guides: [GenerationGuide<Int>] = []
            if let min = s["minimum"] as? Int { guides.append(.minimum(min)) }
            if let max = s["maximum"] as? Int { guides.append(.maximum(max)) }
            return DynamicGenerationSchema(type: Int.self, guides: guides)
        case "number":
            var guides: [GenerationGuide<Double>] = []
            if let min = s["minimum"] as? Double { guides.append(.minimum(min)) }
            if let max = s["maximum"] as? Double { guides.append(.maximum(max)) }
            return DynamicGenerationSchema(type: Double.self, guides: guides)
        case "boolean":
            return DynamicGenerationSchema(type: Bool.self)
        case "array":
            guard let items = s["items"] else {
                throw SchemaError(message: "\(name): an array needs items")
            }
            return DynamicGenerationSchema(
                arrayOf: try schema(items, name: "\(name)_item"),
                minimumElements: s["minItems"] as? Int,
                maximumElements: s["maxItems"] as? Int)
        case "object":
            if s["additionalProperties"] is [String: Any] {
                throw SchemaError(message: "\(name): objects with additionalProperties schemas are not supported")
            }
            let properties = s["properties"] as? [String: Any] ?? [:]
            let required = s["required"] as? [String] ?? []
            var converted: [DynamicGenerationSchema.Property] = []
            for key in propertyOrder(properties, required: required) {
                let prop = properties[key]
                converted.append(DynamicGenerationSchema.Property(
                    name: key,
                    description: (prop as? [String: Any])?["description"] as? String,
                    schema: try schema(prop as Any, name: "\(name)_\(key)"),
                    isOptional: !required.contains(key)))
            }
            return DynamicGenerationSchema(name: name, description: description, properties: converted)
        default:
            throw SchemaError(message: "\(name): type \(type) is not supported")
        }
    }

    private func isNull(_ value: Any) -> Bool {
        guard let s = value as? [String: Any] else { return false }
        return s["type"] as? String == "null" || s["type"] as? [String] == ["null"]
    }

    /// The model writes the properties in this order. JSON objects lose the
    /// order of their keys, so the order of "required" is used, then the name.
    private func propertyOrder(_ properties: [String: Any], required: [String]) -> [String] {
        let first = required.filter { properties[$0] != nil }
        return first + properties.keys.filter { !first.contains($0) }.sorted()
    }
}
