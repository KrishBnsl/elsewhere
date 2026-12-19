"""Offline checks for optional catalog metadata. Never contact services."""
import importlib.util
import os
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("providers", Path(__file__).resolve().parents[1]/"internal/youtube/providers.py")
providers = importlib.util.module_from_spec(spec)
spec.loader.exec_module(providers)


class Providers(unittest.TestCase):
    def test_lastfm(self):
        def get(url, method, **params):
            self.assertEqual(url, providers.LAST)
            self.assertEqual(params["api_key"], "dummy")
            if method == "track.getsimilar":
                return {"similartracks": {"track": [{"artist":{"name":"B"}, "name":"Track"}]}}
            return {"similarartists": {"artist": [{"name":"A"}, {"name":"C"}]}}

        with patch.dict(os.environ, {"LASTFM_API_KEY":"dummy"}), patch.object(providers, "get", get), patch.object(providers, "resolve", lambda *args:args[:2]):
            self.assertEqual(providers.lastfm(dict(artist="A",title="Song")), [("B","Track"), ("C","")])

    def test_external_features(self):
        a = dict(tempo=120,energy=.4)
        self.assertEqual(providers.feature_match(a,dict(tempo=60,energy=.4)),1)
        self.assertLess(providers.feature_match(a,dict(tempo=95,energy=.9)),1)
        self.assertTrue(providers.close_name("K.K.","KK"))
        self.assertFalse(providers.close_name("K","KK"))

    def test_isolation(self):
        with patch.dict(os.environ, {"ELSEWHERE_DISABLE":"external"}):
            self.assertFalse(providers.enabled("lastfm"))
            self.assertTrue(providers.enabled("youtube-radio"))


if __name__=="__main__":
    unittest.main()
