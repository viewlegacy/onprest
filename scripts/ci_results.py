"""Fail the gate unless every selected dependency actually succeeded."""
import json
import os

SELECTED_BY = {
    "ci": "core",
    "docs": "docs",
    "package-linux": "core",
    "integration-linux": "core",
    "package-candidate": "package_all",
    "service-lifecycle": "service",
    "native-tests": "native",
}


def validate(needs):
    if needs["changes"]["result"] != "success":
        raise ValueError("change selection did not succeed")
    scope = needs["changes"]["outputs"]
    for name, domain in SELECTED_BY.items():
        if scope.get(domain) not in ("true", "false"):
            raise ValueError(f"missing or invalid scope: {domain}")
        expected = "success" if scope[domain] == "true" else "skipped"
        actual = needs[name]["result"]
        if actual != expected:
            raise ValueError(f"{name}: {actual}, expected {expected}")


if __name__ == "__main__":
    validate(json.loads(os.environ["NEEDS"]))
