import unittest
from unittest.mock import patch, Mock

import deploy_storage as storage


class StorageTests(unittest.TestCase):
    def test_keep_five_distinct_versions(self):
        images = [dict(Created=str(i), Id=str(i),
                       RepoTags=["barbie-app:before-" + str(i)]) for i in range(8)]
        images[6]["RepoTags"].append("barbie-app:before-duplicate")
        images[0]["RepoTags"] = ["barbie-app:pre-old", "other:latest"]
        images[1]["RepoTags"].append("barbie-app:manual")
        images[7]["RepoTags"].append("barbie-app:latest")
        kept, remove = storage.rotation(images, "7")
        self.assertEqual(kept, set("23456"))
        self.assertEqual(set(remove), {("0", "barbie-app:pre-old"),
                                       ("1", "barbie-app:before-1"),
                                       ("6", "barbie-app:before-duplicate")})

    @patch("deploy_storage.docker", return_value="/var/lib/docker")
    def test_disk_guard(self, docker):
        with patch("shutil.disk_usage", return_value=Mock(free=storage.MIN_FREE)):
            storage.check_space()
        with patch("shutil.disk_usage", side_effect=[Mock(free=storage.MIN_FREE),
                                                    Mock(free=storage.MIN_FREE - 1)]):
            with self.assertRaisesRegex(SystemExit, "Build stopped"):
                storage.check_space()

    @patch("deploy_storage.running_image", return_value="previous")
    @patch("deploy_storage.docker", return_value="candidate")
    def test_failed_release_never_prunes(self, docker, running):
        with self.assertRaisesRegex(SystemExit, "Rotation skipped"):
            storage.cleanup()
        self.assertEqual(docker.call_count, 1)

    @patch("deploy_storage.running_image", return_value="current")
    @patch("deploy_storage.docker", side_effect=["current", "current", "[]", "", ""])
    def test_scoped_cleanup(self, docker, running):
        storage.cleanup()
        self.assertEqual(docker.call_args_list[-2].args, (
            "image", "prune", "-f", "--filter", "label=barbie.stage=build"))
        self.assertEqual(docker.call_args_list[-1].args, (
            "builder", "prune", "-af", "--filter", "until=24h", "--keep-storage", "2GB"))
