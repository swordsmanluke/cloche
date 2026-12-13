Feature: Trends pass-rate graph event names stay readable
  On the Trends page the event names (change markers) on the pass-rate graph
  overlap when events are close together. Each name must be readable, either
  through a legend or through staggered label heights. Layout checks that need
  a browser are bound to a node layout test that is a deliverable of this task:
  a new internal/adapters/web/trends-markers-layout.test.js that renders the
  Trends page with crowded events at 1280px and 375px and asserts no two
  event labels overlap. The steps check the test exists and covers those cases.

  Scenario: Events on different days each keep a readable name
    Given a project with three events a week apart on the pass-rate graph
    When the Trends page is rendered
    Then every event name is shown on the graph or in its legend
    And no two event names occupy the same space

  Scenario: Many events close together do not collide
    Given a project with twelve events on consecutive days on the pass-rate graph
    When the Trends page is rendered
    Then every event name is shown on the graph or in its legend
    And no two event labels on the graph overlap

  Scenario: Events on the same day are all named
    Given a project with four events on the same day on the pass-rate graph
    When the Trends page is rendered
    Then all four event names appear in the page
    And no two event labels on the graph overlap

  Scenario: Event names stay readable at a narrow viewport
    Given a project with twelve events on consecutive days on the pass-rate graph
    When the Trends page is laid out at a 375px wide viewport
    Then no event label overlaps another or is cut off by the graph edge
    And the page does not scroll horizontally

  Scenario: A long event name does not hide its neighbours
    Given a project with two events a day apart, one with a 60 character name
    When the Trends page is rendered
    Then both event names remain readable and do not overlap

  Scenario: The graph still draws the pass-rate line and event markers (guard: keeps working)
    Given a project with three events a week apart on the pass-rate graph
    When the Trends page is rendered
    Then the graph has a pass-rate line and one dashed marker per event

  Scenario: The layout test covers crowded events at both widths
    Given the Trends marker layout test file
    Then it exists, renders at 1280px and 375px, and uses at least ten close events

  Scenario: The dashboard docs describe how event names are laid out
    Given the web dashboard documentation page for Trends
    Then its Trends section describes the legend or staggered labels for event names
