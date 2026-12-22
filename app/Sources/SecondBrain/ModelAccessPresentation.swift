import Foundation

/// Maps the CLI's classified probe-failure codes (ai.TestErrorCode: the
/// `test_error_code` field on catalog entries and `code` on test results)
/// to short badge labels and actionable guidance. Pure and unit-tested;
/// the raw error detail always accompanies this, never replaced by it.
enum ModelAccessPresentation {
    struct Guidance: Equatable {
        /// What the guidance's action button does: open an external URL (the
        /// Vertex AI console for a permission denial) or land on the Settings
        /// window's AI tab (the fix surface for bad credentials). An enum
        /// rather than a bare URL so an in-app destination is expressible:
        /// the bad_credentials case used to leave the action slot empty
        /// because "open Settings on the AI tab" had no representation.
        enum Action: Equatable {
            case url(URL)
            case aiSettings
        }

        let badge: String
        let title: String
        let advice: String
        let actionLabel: String?
        let action: Action?

        /// The external URL when the action is one; nil for in-app actions.
        var actionURL: URL? {
            if case .url(let u) = action { return u }
            return nil
        }
    }

    /// Guidance for a classified code. `remediation` (the CLI's own hint)
    /// wins as the advice text when present; note the catalog persists only
    /// the code (not the remediation), so persistent surfaces like the
    /// picker callout use the local fallback text while transient probe
    /// results carry the CLI's own wording. `region` scopes the Vertex AI
    /// console link when passed a GCP project ID. `strategy` is retained for
    /// call-site compatibility.
    static func guidance(code: String?, provider: String, remediation: String? = nil, region: String? = nil, strategy: String? = nil) -> Guidance? {
        guard let code, !code.isEmpty, code != "unknown" else { return nil }
        let advice: String
        var actionLabel: String?
        var action: Guidance.Action?
        switch code {
        case "access_denied", "permission_denied":
            if provider == "gemini" || provider == "google" {
                advice = remediation ?? "Your Google Cloud project or account lacks permission for this model. Ensure the Vertex AI API (aiplatform.googleapis.com) is enabled and your account has roles/aiplatform.user, or configure a Gemini API key (BYOK)."
                actionLabel = "Open Vertex AI console"
                action = .url(vertexAIConsoleURL(project: region))
            } else {
                advice = remediation ?? "Your account cannot invoke this model yet. Check permissions for \(ProviderDisplay.name(provider))."
            }
            return Guidance(badge: "no access", title: "This account can't invoke the model", advice: advice, actionLabel: actionLabel, action: action)
        case "bad_credentials":
            advice = remediation ?? "Credentials are missing, expired, or invalid for \(ProviderDisplay.name(provider))."
            // The fix surface for a bad key is the Settings AI tab, in-app.
            return Guidance(badge: "bad credentials", title: "Credentials problem", advice: advice, actionLabel: "Open AI settings", action: .aiSettings)
        case "throttled":
            advice = remediation ?? "The request was rate-limited, so the model very likely works. Retry in a minute, or lower Embed concurrency under Advanced settings."
            return Guidance(badge: "throttled", title: "Rate-limited (the model likely works)", advice: advice, actionLabel: nil, action: nil)
        case "not_found":
            advice = remediation ?? "The model ID wasn't found for this account or region."
            return Guidance(badge: "not found", title: "Model not found", advice: advice, actionLabel: nil, action: nil)
        case "provider_unreachable":
            if provider == "llama-local" {
                advice = remediation ?? "On-device Gemma model weights may not be downloaded yet, or the local runtime could not start. Download the local models in Settings and retry."
            } else {
                advice = remediation ?? "The provider endpoint is unreachable. Check your network, or that the local server is running."
            }
            return Guidance(badge: "unreachable", title: "Provider unreachable", advice: advice, actionLabel: nil, action: nil)
        case "timeout":
            advice = remediation ?? "The probe timed out. Retry; the model may be cold-starting."
            return Guidance(badge: "timeout", title: "Probe timed out", advice: advice, actionLabel: nil, action: nil)
        case "incompatible":
            advice = remediation ?? "2nb doesn't support this model's invoke path, so it was not called."
            return Guidance(badge: "incompatible", title: "Not supported by 2nb", advice: advice, actionLabel: nil, action: nil)
        case "invalid_request":
            advice = remediation ?? "The provider rejected the request as invalid; the model may need a different invoke strategy."
            return Guidance(badge: "invalid request", title: "Request rejected", advice: advice, actionLabel: nil, action: nil)
        default:
            return Guidance(badge: code.replacingOccurrences(of: "_", with: " "), title: "Test failed (\(code))", advice: remediation ?? "", actionLabel: nil, action: nil)
        }
    }

    /// Short badge label for a model row: the classified code when present,
    /// else the generic "failed" for an unclassified failure.
    static func badgeLabel(testError: String?, testErrorCode: String?, provider: String) -> String? {
        guard let err = testError, !err.isEmpty else { return nil }
        if let g = guidance(code: testErrorCode, provider: provider) { return g.badge }
        return "failed"
    }

    /// The Google Cloud Vertex AI console page, project-scoped when known.
    static func vertexAIConsoleURL(project: String? = nil) -> URL {
        if let project, !project.isEmpty,
           project.range(of: "^[a-z0-9-]+$", options: .regularExpression) != nil {
            return URL(string: "https://console.cloud.google.com/vertex-ai/?project=\(project)") ?? URL(string: "https://console.cloud.google.com/vertex-ai/")!
        }
        return URL(string: "https://console.cloud.google.com/vertex-ai/")!
    }
}
