"""Tests for the real-app capture protocol (no Docker required)."""
import unittest
from capture import payload_for, parsed_result, verify_saved


class CaptureTests(unittest.TestCase):
    def test_schema_mapping_preserves_required_negate_and_values(self):
        fmt = {"id": "format", "json": {"specifications": [
            {"name": "codec", "implementation": "ReleaseTitleSpecification",
             "negate": True, "required": True, "fields": {"value": "AV1"}}
        ]}}
        schema = {"ReleaseTitleSpecification": {
            "implementation": "ReleaseTitleSpecification", "fields": [{"name": "value", "value": ""}]}}
        result = payload_for(fmt, schema, "isolated")
        self.assertEqual(result["specifications"][0]["fields"][0]["value"], "AV1")
        self.assertTrue(result["specifications"][0]["negate"])
        self.assertTrue(result["specifications"][0]["required"])
        self.assertEqual(schema["ReleaseTitleSpecification"]["fields"][0]["value"], "")
        verify_saved(result, result)
        changed = payload_for(fmt, schema, "isolated")
        changed["specifications"][0]["required"] = False
        with self.assertRaises(RuntimeError):
            verify_saved(result, changed)
        with self.assertRaises(RuntimeError):
            payload_for(fmt, {}, "isolated")

    def test_capture_uses_returned_ids_not_display_names(self):
        response = {"title": "foo", "parsedEpisodeInfo": {}, "customFormats": [{"id": 2}, {"id": 1}]}
        self.assertEqual(parsed_result(response, "parsedEpisodeInfo", {1: "b", 2: "a"}),
                         {"parsed": True, "matches": ["a", "b"]})
        with self.assertRaises(KeyError):
            parsed_result(response, "parsedEpisodeInfo", {1: "b"})
        response["customFormats"].append({"id": 1})
        with self.assertRaises(RuntimeError):
            parsed_result(response, "parsedEpisodeInfo", {1: "b", 2: "a"})

    def test_unparsed_is_not_a_transport_failure(self):
        self.assertEqual(parsed_result({"title": "foo"}, "parsedMovieInfo", {}),
                         {"parsed": False, "matches": []})
        with self.assertRaises(RuntimeError):
            parsed_result({"error": "bad"}, "parsedMovieInfo", {})
        with self.assertRaises(RuntimeError):
            parsed_result({"title": "foo", "parsedMovieInfo": {}}, "parsedMovieInfo", {})


if __name__ == "__main__":
    unittest.main()
