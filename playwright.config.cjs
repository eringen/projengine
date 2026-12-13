const {defineConfig}=require('@playwright/test');
module.exports=defineConfig({testDir:'./test',workers:1,timeout:30000,use:{browserName:'chromium',launchOptions:process.env.PLAYWRIGHT_CHROME?{executablePath:process.env.PLAYWRIGHT_CHROME}:{channel:'chrome'},viewport:{width:1440,height:1000},trace:'retain-on-failure'},reporter:'list'});
