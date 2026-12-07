package com.mooncast.app.player

import com.mooncast.app.api.PlayerEpisodeArg
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MoonCastPlayerSwitchTest {

    @Test
    fun explicit_switch_with_blank_fid_never_inherits_previous_fid() {
        val target = PlayerEpisodeArg(
            fid = "",
            title = "第110集",
            fileName = "EP110.mp4",
            episodeName = "第110集",
            shareFid = "share_110"
        )
        val plan = MoonCastPlayerActivity.buildEpisodeSwitchPlan(
            mode = "preview",
            ep = target,
            index = 109,
            previousIndex = 153,
            previousFid = "fid_154",
            launchFid = "fid_154",
            isExplicitSwitch = true
        )
        assertEquals("", plan.rawFid)
        assertEquals("share_110", plan.effectiveShareFid)
        assertTrue(plan.forceShareSwitch)
        assertEquals("", plan.initialCurrentFid)
    }

    @Test
    fun explicit_switch_with_stale_or_share_fid_forces_share_switch() {
        val sameAsPrev = PlayerEpisodeArg(
            fid = "fid_154",
            title = "第110集",
            fileName = "EP110.mp4",
            shareFid = "share_110"
        )
        val planPrev = MoonCastPlayerActivity.buildEpisodeSwitchPlan(
            mode = "preview",
            ep = sameAsPrev,
            index = 109,
            previousIndex = 153,
            previousFid = "fid_154",
            launchFid = "fid_154",
            isExplicitSwitch = true
        )
        assertTrue(planPrev.forceShareSwitch)
        assertEquals("", planPrev.initialCurrentFid)

        val sameAsShare = PlayerEpisodeArg(
            fid = "share_110",
            title = "第110集",
            fileName = "EP110.mp4",
            shareFid = "share_110"
        )
        val planShare = MoonCastPlayerActivity.buildEpisodeSwitchPlan(
            mode = "preview",
            ep = sameAsShare,
            index = 109,
            previousIndex = 153,
            previousFid = "fid_154",
            launchFid = "fid_154",
            isExplicitSwitch = true
        )
        assertTrue(planShare.forceShareSwitch)
        assertEquals("", planShare.initialCurrentFid)
    }

    @Test
    fun explicit_switch_back_to_cached_episode_uses_its_own_fid() {
        val cached = PlayerEpisodeArg(
            fid = "fid_154",
            title = "第154集",
            fileName = "EP154.mp4",
            shareFid = "share_154"
        )
        val plan = MoonCastPlayerActivity.buildEpisodeSwitchPlan(
            mode = "preview",
            ep = cached,
            index = 153,
            previousIndex = 109,
            previousFid = "fid_110",
            launchFid = "fid_154",
            isExplicitSwitch = true
        )
        assertEquals("fid_154", plan.rawFid)
        assertFalse(plan.forceShareSwitch)
        assertEquals("fid_154", plan.initialCurrentFid)
    }

    @Test
    fun initial_load_can_fallback_to_launch_fid_when_episode_fid_blank() {
        val initialEp = PlayerEpisodeArg(
            fid = "",
            title = "第154集",
            fileName = "EP154.mp4",
            shareFid = "share_154"
        )
        val plan = MoonCastPlayerActivity.buildEpisodeSwitchPlan(
            mode = "preview",
            ep = initialEp,
            index = 153,
            previousIndex = 153,
            previousFid = "fid_154",
            launchFid = "fid_154",
            isExplicitSwitch = false
        )
        assertEquals("fid_154", plan.rawFid)
        assertFalse(plan.forceShareSwitch)
        assertEquals("fid_154", plan.initialCurrentFid)
    }
}
