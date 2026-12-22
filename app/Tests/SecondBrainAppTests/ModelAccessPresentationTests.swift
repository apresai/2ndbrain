import Foundation
import Testing
@testable import SecondBrain

@Test("access_denied maps to Vertex AI guidance with a console link on gemini")
func accessDeniedGuidance() {
    let g = ModelAccessPresentation.guidance(code: "access_denied", provider: "gemini", region: "my-gcp-project")
    #expect(g?.badge == "no access")
    #expect(g?.advice.contains("Vertex AI API") == true)
    #expect(g?.actionLabel == "Open Vertex AI console")
    #expect(g?.actionURL?.absoluteString == "https://console.cloud.google.com/vertex-ai/?project=my-gcp-project")

    // Non-gemini access denial gets no console link.
    let local = ModelAccessPresentation.guidance(code: "access_denied", provider: "llama-local")
    #expect(local?.actionURL == nil)
}

@Test("the CLI's own remediation text wins over the local fallback")
func remediationWins() {
    let g = ModelAccessPresentation.guidance(code: "bad_credentials", provider: "gemini", remediation: "Refresh your Google ADC session.")
    #expect(g?.advice == "Refresh your Google ADC session.")
}

@Test("bad_credentials carries the in-app Open AI settings action; access_denied stays a URL")
func badCredentialsActionRoutesToSettings() {
    let bad = ModelAccessPresentation.guidance(code: "bad_credentials", provider: "gemini")
    #expect(bad?.actionLabel == "Open AI settings")
    #expect(bad?.action == .aiSettings)
    // In-app action means no external URL.
    #expect(bad?.actionURL == nil)

    let denied = ModelAccessPresentation.guidance(code: "access_denied", provider: "gemini", region: "my-gcp-project")
    if case .url = denied?.action {} else {
        Issue.record("gemini access_denied should carry a URL action, got \(String(describing: denied?.action))")
    }
}

@Test("every classified code maps; unknown and nil do not")
func codeMapping() {
    for code in ["access_denied", "bad_credentials", "throttled", "not_found", "provider_unreachable", "timeout", "incompatible", "invalid_request"] {
        #expect(ModelAccessPresentation.guidance(code: code, provider: "gemini") != nil, "\(code) should map")
    }
    #expect(ModelAccessPresentation.guidance(code: nil, provider: "gemini") == nil)
    #expect(ModelAccessPresentation.guidance(code: "", provider: "gemini") == nil)
    #expect(ModelAccessPresentation.guidance(code: "unknown", provider: "gemini") == nil)
    // A future code the app doesn't know renders generically, never crashes.
    let future = ModelAccessPresentation.guidance(code: "quota_exhausted", provider: "gemini")
    #expect(future?.badge == "quota exhausted")
}

@Test("badgeLabel classifies failures and stays quiet otherwise")
func badgeLabels() {
    #expect(ModelAccessPresentation.badgeLabel(testError: "403", testErrorCode: "access_denied", provider: "gemini") == "no access")
    #expect(ModelAccessPresentation.badgeLabel(testError: "boom", testErrorCode: nil, provider: "gemini") == "failed")
    #expect(ModelAccessPresentation.badgeLabel(testError: nil, testErrorCode: nil, provider: "gemini") == nil)
    #expect(ModelAccessPresentation.badgeLabel(testError: "", testErrorCode: "access_denied", provider: "gemini") == nil)
}

@Test("Vertex AI console URL degrades without a project and refuses non-project tokens")
func consoleURLFallback() {
    #expect(ModelAccessPresentation.vertexAIConsoleURL(project: nil).absoluteString == "https://console.cloud.google.com/vertex-ai/")
    for hostile in ["evil.com/?", "proj.evil.com", "a b", "MY-PROJECT"] {
        #expect(ModelAccessPresentation.vertexAIConsoleURL(project: hostile).absoluteString == "https://console.cloud.google.com/vertex-ai/", "\(hostile) must fall back")
    }
    #expect(ModelAccessPresentation.vertexAIConsoleURL(project: "apresai").absoluteString == "https://console.cloud.google.com/vertex-ai/?project=apresai")
}

@Test("AIProbeResult decodes code and remediation from models test JSON")
func probeResultDecodesTaxonomy() {
    let json = #"{"model_id":"gemini-4-hydrogen","provider":"gemini","type":"generation","ok":false,"detail":"403 permission denied","latency":"512ms","code":"access_denied","remediation":"Enable Vertex AI API.","invoke_strategy":"gemini_vertex"}"#
    let r = try! JSONDecoder().decode(AIProbeResult.self, from: Data(json.utf8))
    #expect(r.errorCode == "access_denied")
    #expect(r.remediation?.contains("Vertex AI API") == true)
    #expect(r.invokeStrategy == "gemini_vertex")
    // Pre-taxonomy CLI: fields absent, decode still succeeds.
    let legacy = try! JSONDecoder().decode(AIProbeResult.self, from: Data(#"{"model_id":"m","provider":"gemini","type":"generation","ok":true,"latency":"100ms"}"#.utf8))
    #expect(legacy.errorCode == nil)
    #expect(legacy.invokeStrategy == nil)
}
