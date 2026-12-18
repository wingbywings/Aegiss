import SwiftUI

@MainActor
private final class Counter: ObservableObject {
    @Published var value = 0
    @Published var failure = false
    var bridge: AegissNativeBridge?

    func start(active: Bool) {
        if bridge == nil && !failure {
            do {
                let config = ProcessInfo.processInfo.environment
                guard let token = config["AEGISS_FIXTURE_TOKEN"],
                      let port = config["AEGISS_FIXTURE_PORT"].flatMap(UInt16.init) else { throw FixtureError.configuration }
                let container = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
                let ledger = config["AEGISS_FIXTURE_LEDGER"].map { URL(fileURLWithPath: $0) } ?? container.appendingPathComponent("aegiss-fixture-ledger.json")
                bridge = try AegissNativeBridge(port: port, token: token, stateURL: ledger, observe: { [weak self] in
                    guard let self else { throw FixtureError.configuration }
                    return .init(title: "Aegiss Native Fixture · \(value)", state: String(value),
                                 controls: [.init(id: "advance", label: "Advance test counter")])
                }, press: { [weak self] id in
                    guard let self, id == "advance" else { throw FixtureError.configuration }
                    advance()
                })
            } catch {
                failure = true
            }
        }
        bridge?.setActive(active)
    }

    func advance() { value += 1 }
    enum FixtureError: Error { case configuration }
}

@main
struct CounterApp: App {
    @StateObject private var counter = Counter()
    @Environment(\.scenePhase) private var phase

    var body: some Scene {
        WindowGroup {
            VStack(spacing: 24) {
                Text("Aegiss Native Fixture").font(.headline)
                Text(String(counter.value)).font(.system(size: 64).monospacedDigit())
                    .accessibilityLabel("Counter \(counter.value)")
                Button("Advance test counter") { counter.advance() }
                if counter.failure { Text("Bridge unavailable") }
            }
            .padding(32)
            .onAppear { counter.start(active: phase == .active) }
            .onChange(of: phase) { _, value in counter.start(active: value == .active) }
        }
    }
}
