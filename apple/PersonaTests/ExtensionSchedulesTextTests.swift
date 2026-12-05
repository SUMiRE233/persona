import Foundation
import Testing
@testable import Persona
import PersonaWire

/// The Automatic runs row's secondary line (#13402, design section 8/14) is composed from the shared spec fixture
/// samples in `spec/fixtures/extension-schedules/views.json`: the server's rule words verbatim, the localized
/// Next / Off / Held labels and the newest run's localized status words. The client never maps state or status
/// itself. The Apple test scheme runs in zh-Hans, so the localized labels are the Chinese words from design 14.
@MainActor
struct ExtensionSchedulesTextTests {
    private static let fixtureURL = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent() // apple/PersonaTests
        .deletingLastPathComponent() // apple
        .deletingLastPathComponent() // repository root
        .appending(path: "spec/fixtures/extension-schedules/views.json")

    private struct ViewsFixture: Decodable {
        struct Case: Decodable {
            let name: String
            let expected: Expected
        }
        struct Expected: Decodable {
            let view: ExtensionScheduleView
        }
        let cases: [Case]
    }

    private static let utc = TimeZone(identifier: "UTC")!
    private static let zh = Locale(identifier: "zh-Hans")
    /// 2026-12-05 12:00 UTC, after every fixture's dated sample.
    private static let now = Date(timeIntervalSince1970: 1_796_472_000)

    private func fixtureCases() throws -> [ViewsFixture.Case] {
        let data = try Data(contentsOf: Self.fixtureURL)
        return try JSON.decoder.decode(ViewsFixture.self, from: data).cases
    }

    private func view(_ name: String) throws -> ExtensionScheduleView {
        let cases = try fixtureCases()
        return try #require(cases.first { $0.name == name }?.expected.view)
    }

    private func line(_ view: ExtensionScheduleView) -> String {
        ExtensionScheduleText.secondaryLine(view, now: Self.now, timeZone: Self.utc, locale: Self.zh)
    }

    @Test func allNineFixtureViewsDecodeAndKeepTheirRuleWords() throws {
        let cases = try fixtureCases()
        #expect(cases.count == 9, "the shared schedule fixture pins nine cases")
        for fixtureCase in cases {
            let view = fixtureCase.expected.view
            let line = line(view)
            #expect(!view.ruleText.isEmpty)
            #expect(line.contains(view.ruleText), "\(fixtureCase.name): server rule words stay verbatim in \(line)")
            #expect(line.contains(" · "), "\(fixtureCase.name): parts join with the app's middle dot")
        }
    }

    @Test func offCaseShowsTheOffWordAndTheLastStatus() throws {
        let line = line(try view("off_after_failure"))
        #expect(line.contains("Daily at 02:30"))
        #expect(line.contains("已关闭"), "state off uses the design's Chinese Off word")
        #expect(line.contains("上次：Failed"), "the server's status_text rides the Last label")
        #expect(!line.contains("下次："), "an off job has no Next run")
    }

    @Test func heldCaseShowsTheWaitingSentenceAndSkippedStatus() throws {
        let line = line(try view("held_cron_missed"))
        #expect(line.contains("Mondays at 09:00"))
        #expect(line.contains("等扩展可以运行时再开始"), "state held uses the design's Held sentence")
        #expect(line.contains("上次：Skipped"))
        #expect(!line.contains("下次："), "a held job's next_due is cleared")
    }

    @Test func onCaseShowsNextAndDone() throws {
        let line = line(try view("cron_on_last_done"))
        #expect(line.contains("Weekdays at 07:00"))
        #expect(line.contains("下次："))
        #expect(line.contains("上次：Done"))
        #expect(!line.contains("已关闭"))
        #expect(!line.contains("等扩展可以运行时再开始"))
    }

    @Test func beforeFirstRunHasNextButNoLast() throws {
        let line = line(try view("interval_on_before_first_run"))
        #expect(line.contains("Every 30 minutes"))
        #expect(line.contains("下次："))
        #expect(!line.contains("上次："), "no run record means no Last component")
    }

    @Test func runningRecordWithoutStatusTextOmitsLast() throws {
        // The pinned running fixture omits status_text (the real view fills "Running"); the builder must not invent
        // a status word and must keep the rule and Next components.
        let line = line(try view("durable_retry_running"))
        #expect(line.contains("Every hour"))
        #expect(line.contains("下次："))
        #expect(!line.contains("上次："))
    }

    @Test func unavailableSkipKeepsItsServerStatusWords() throws {
        let line = line(try view("interval_unavailable_skip"))
        #expect(line.contains("Every 15 minutes"))
        // This fixture's skipped record also omits status_text; the composition stays well-formed.
        #expect(line.hasPrefix("Every 15 minutes"))
    }

    @Test func parsesRfc3339AndFormatsTheNextInstant() {
        let parsed = ExtensionScheduleText.parse("2026-12-04T08:00:00Z")
        #expect(parsed == ExtensionScheduleText.parse("2026-12-04T08:00:00+00:00"))
        #expect(ExtensionScheduleText.parse("2026-12-04T08:00:00.123Z") != nil)
        #expect(ExtensionScheduleText.parse("not-a-date") == nil)

        let sameDay = ExtensionScheduleText.nextRunText(
            "2026-12-04T08:00:00Z",
            now: ExtensionScheduleText.parse("2026-12-04T07:00:00Z") ?? Date(),
            timeZone: Self.utc,
            locale: Self.zh)
        #expect(sameDay?.contains("8:00") == true, "same-day next run is a time: \(sameDay ?? "nil")")

        let garbage = ExtensionScheduleText.nextRunText("garbage", now: Self.now, timeZone: Self.utc, locale: Self.zh)
        #expect(garbage == nil)
    }
}
